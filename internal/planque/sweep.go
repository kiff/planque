package planque

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// pkDue holds one item per grant that has a deadline, keyed by when
// (dueSK), so the scheduled sweep finds what's due without reading every
// account. A grant missing from it is still expired on its next read.
const pkDue = "DUE"

// dueSK keys a deadline by its whole second, rounded up, so an entry is
// never due before its deadline (kiff/planque#23 C). Entries written before
// were rounded down; the sweep reads either.
func dueSK(at time.Time, tenant, id string) string {
	return ceilSecond(at).Format(time.RFC3339) + "#" + tenant + "#" + id
}

func ceilSecond(at time.Time) time.Time {
	at = at.UTC()
	if t := at.Truncate(time.Second); t.Before(at) {
		return t.Add(time.Second)
	}
	return at
}

func parseDue(sk string) (at time.Time, tenant, id string, ok bool) {
	parts := strings.SplitN(sk, "#", 3)
	if len(parts) != 3 {
		return time.Time{}, "", "", false
	}
	at, err := time.Parse(time.RFC3339, parts[0])
	return at, parts[1], parts[2], err == nil
}

// deadline is when g's registration in KIFF must have finished
// (RegisterBy), when g must be confirmed (a sign-in) or its tools approved (a
// held sign-in), as expire reads them, when a connected grant's new
// sign-in must be done (a renewal), or when a request nobody signed ends
// (pendingTTL); zero when it has none.
func (g *Grant) deadline() time.Time {
	if g.registering() && !g.RegisterBy.IsZero() {
		// Its registration in KIFF must finish by then (registerTTL).
		return g.RegisterBy
	}
	if g.Request.Connector != nil && g.Status == StatusApproved {
		return g.HeldUntil
	}
	if g.Status == StatusSignedIn && !g.ConfirmBy.IsZero() {
		return g.ConfirmBy
	}
	if g.SignedIn && (g.Status == StatusListed || g.Status == StatusPending) && !g.HeldUntil.IsZero() {
		return g.HeldUntil
	}
	if g.renewing() {
		return g.Renewal.By
	}
	if g.waitsForApproval() {
		if asked, err := time.Parse(time.RFC3339, g.Request.CreatedAt); err == nil {
			return asked.Add(pendingTTL)
		}
	}
	// A connection first holding Setup's reads alone, whose tools were never
	// asked for: a week past its request it ends (abandonedDraft).
	if g.draftOnReads() {
		if asked, err := time.Parse(time.RFC3339, g.Request.CreatedAt); err == nil {
			return asked.Add(pendingTTL)
		}
	}
	if g.waitsForSignIn() {
		return g.Approval.ApprovedAt.Add(pendingTTL)
	}
	return time.Time{}
}

// pendingTTL is how long a request waits for the owner's signature: past
// it, the request ends as not approved in time. Before, a request nobody
// signed waited for ever, outliving its taf, ready to be approved by
// mistake.
const pendingTTL = 7 * 24 * time.Hour

// waitsForApproval says g is a request nobody signed yet: pending, with no
// sign-in or key held for it and no tools connected (tools added to a
// connected grant have their own day, holdTTL). One asked for with its tools
// on another grant's sign-in or key holds nothing of its own, so it waits and
// ends as any request; one that was listed there first holds it for its day.
func (g *Grant) waitsForApproval() bool {
	holds := g.SignedIn && (g.TokenOf == "" || !g.HeldUntil.IsZero())
	return g.Status == StatusPending && !holds && g.Connected == nil
}

// waitsForSignIn says g was approved by the owner's phone and nobody signed
// in to it: a vendor's sign-in not done, or a key not given. A connector's
// grant has its own deadline (HeldUntil). Before, such a grant had none, and
// stayed approved for ever, its sign-in link ready to be walked a month on.
func (g *Grant) waitsForSignIn() bool {
	return g.Status == StatusApproved && g.Request.Connector == nil && !g.SignedIn && g.Connected == nil &&
		g.Approval != nil && !g.Approval.ApprovedAt.IsZero()
}

// renewing says g is connected with a new sign-in under way (Renewal).
func (g *Grant) renewing() bool {
	return g.Status == StatusConnected && g.Renewal != nil
}

// overdue says g's deadline passed. Such a grant acts on nothing, whether
// or not its expiry could be saved yet: the sweep or the next read finishes
// revoking it. A renewal's deadline is the new sign-in's alone: the one in
// use goes on working, and only the new one is dropped.
func (s *Server) overdue(g *Grant) bool {
	if g.renewing() {
		return false
	}
	d := g.deadline()
	return !d.IsZero() && s.now().After(d)
}

// markDue indexes g's deadline, before g is saved with it: a grant is never
// stored with a deadline the sweep can't find (kiff/planque#23 B). An entry
// whose save then fails is harmless, since the sweep checks the grant
// itself. It's kept a week past its deadline, by which time the sweep has
// long removed it.
func (s *Server) markDue(ctx context.Context, g *Grant) error {
	at := g.deadline()
	if at.IsZero() {
		return nil
	}
	it := store.Item{PK: pkDue, SK: dueSK(at, g.Tenant, g.ID), Doc: []byte("{}"), TTL: at.Add(7 * 24 * time.Hour).Unix()}
	if err := s.KV.Put(ctx, it, store.Cond{}); err != nil {
		return fmt.Errorf("index the grant's deadline: %w", err)
	}
	return nil
}

// Sweep expires every grant whose deadline has passed: a sign-in nobody
// confirmed, and a sign-in whose tools nobody approved, are revoked on time
// even if nobody reads them again. It returns how many it ended, and the
// first error. An entry goes only once its work is done (kiff/planque#23 A):
// the grant is gone, it moved on to another deadline, or its expiry is
// saved with its tokens revoked. Any failure keeps the entry for the next
// sweep.
func (s *Server) Sweep(ctx context.Context) (int, error) {
	// Only what's due: anyone may call the sweep, so a call reads no
	// further than its work ("~" sorts after any tenant or grant id).
	now, ended := s.now(), 0
	items, err := s.KV.QueryTo(ctx, pkDue, now.UTC().Truncate(time.Second).Format(time.RFC3339)+"#~#~")
	if err != nil {
		return 0, err
	}
	var first error
	for _, it := range items {
		// Out of time: the entries left wait for the next sweep, never one
		// warning each for calls that can't be made.
		if ctx.Err() != nil {
			return ended, cmpErr(first, ctx.Err())
		}
		at, tenant, id, ok := parseDue(it.SK)
		if ok && at.After(now) {
			break // in order of deadline: the rest are later
		}
		if ok {
			done, n, err := s.settleDue(ctx, at, tenant, id)
			ended += n
			if err != nil {
				s.log().WarnContext(ctx, "sweep: a grant's expiry waits for the next sweep", slog.String("grant", id), logerr.Err(err))
				first = cmpErr(first, err)
				continue
			}
			if !done {
				continue
			}
		}
		if _, _, err := s.KV.Delete(ctx, pkDue, it.SK); err != nil {
			first = cmpErr(first, err)
		}
	}
	return ended, first
}

func cmpErr(first, err error) error {
	if first != nil {
		return first
	}
	return err
}

// settleDue does what the due entry at `at` asks of grant id: done says the
// entry can go, ended whether this ended the grant.
func (s *Server) settleDue(ctx context.Context, at time.Time, tenant, id string) (done bool, ended int, err error) {
	g, err := s.loadGrant(ctx, tenant, id)
	if errors.Is(err, errNotFound) {
		return true, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	d := g.deadline()
	// Moved on: no deadline now, or another one, which has its own entry.
	// An entry is d's whole second, rounded up (or, written before, down).
	if d.IsZero() || d.UTC().Truncate(time.Second).After(at) || ceilSecond(d).Before(at) {
		return true, 0, nil
	}
	if !s.now().After(d) {
		return false, 0, nil
	}
	ok, err := s.expire(ctx, g)
	if err != nil {
		return false, 0, err
	}
	if !ok {
		return false, 0, nil
	}
	return true, 1, nil
}

// sweep is the scheduled call (EventBridge, hourly). Only the schedule's own
// event runs it (lambda.Scheduled): it reads every grant, and lists every
// active purchase card at Stripe, so a call from anyone else is a 404 that
// does nothing.
//
// Its phases run in sweepPhases' order, each within the run's own deadline
// (sweepRun): a phase isn't started with less than sweepFloor left, and the
// phases not reached are logged by name, so a slow hour ends cleanly, never
// killed in the middle of one. On the first pass each phase also has its own
// share of what's left (sweepShare), so one slow phase can't take the time of
// the phases after it; a phase its share cut runs again, in order, with what
// the run has left once every phase has had its turn. Each phase's work is
// kept in the store until it's done, so a phase cut short carries on from
// there at the next hour's run. A run that leaves any unreached or unfinished,
// two or more in a row, logs it as an error (sweepSkipped), so a tail skipped
// every hour is seen. Its last line names each phase and the time it took.
func (s *Server) sweep(w http.ResponseWriter, r *http.Request) {
	if !lambda.Scheduled(r.Context()) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := sweepRun(r.Context())
	defer cancel()
	ended, err := 0, error(nil)
	phases := s.sweepPhases(&ended, &err)
	took := make([]time.Duration, len(phases))
	// One phase, within ctx; out says it was cut by time (its context ended),
	// failed says a store's own error stops the run.
	run := func(ctx context.Context, i int) (out, failed bool) {
		start := s.now()
		phases[i].run(ctx)
		took[i] += s.now().Sub(start)
		out = ctx.Err() != nil
		// A phase cut by time is out of time like any other; a store's own
		// error still fails the run.
		if err != nil && out {
			s.log().WarnContext(ctx, "sweep: a phase stopped at its time", slog.String("phase", phases[i].name), logerr.Err(err))
			err = nil
		}
		return out, err != nil
	}
	enough := func() bool {
		d, ok := ctx.Deadline()
		return !ok || d.Sub(s.now()) >= sweepFloor
	}
	// First pass: every phase in order, each within its share.
	var cut, skipped []int
	for i := range phases {
		if !enough() {
			for j := i; j < len(phases); j++ {
				skipped = append(skipped, j)
			}
			break
		}
		pctx, pcancel := sweepShare(ctx, s.now(), len(phases)-i)
		out, failed := run(pctx, i)
		pcancel()
		if failed {
			s.fail(w, r, err)
			return
		}
		if out {
			cut = append(cut, i)
		}
	}
	// Second pass: the phases their share cut, with what the run has left.
	for k, i := range cut {
		if !enough() {
			skipped = append(skipped, cut[k:]...)
			break
		}
		out, failed := run(ctx, i)
		if failed {
			s.fail(w, r, err)
			return
		}
		if out {
			skipped = append(skipped, i)
		}
	}
	sort.Ints(skipped)
	names := make([]string, 0, len(skipped))
	for _, i := range skipped {
		names = append(names, phases[i].name)
	}
	s.sweepSkipped(r.Context(), names)
	if ended > 0 {
		s.log().InfoContext(ctx, "sweep ended grants", slog.Int("ended", ended))
	}
	s.log().InfoContext(r.Context(), "sweep: done", slog.String("took", phaseTimes(phases, took)), slog.Int("ended", ended))
	writeJSON(w, http.StatusOK, map[string]int{"ended": ended})
}

// sweepShare is a phase's own context on the first pass: an equal share of
// what the run has left among the phases still to run, never past the run's
// own deadline. With no deadline (a test, a local run), the run's own.
func sweepShare(ctx context.Context, now time.Time, left int) (context.Context, context.CancelFunc) {
	d, ok := ctx.Deadline()
	if !ok || left < 1 {
		return context.WithCancel(ctx)
	}
	return context.WithDeadline(ctx, now.Add(d.Sub(now)/time.Duration(left)))
}

// phaseTimes is each phase's name and the time it took, in milliseconds, in
// the order they run: "cards=120 tokens=40 …".
func phaseTimes(ps []sweepPhase, took []time.Duration) string {
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = strings.ReplaceAll(p.name, " ", "_") + "=" + strconv.FormatInt(took[i].Milliseconds(), 10)
	}
	return strings.Join(parts, " ")
}

func phaseNames(ps []sweepPhase) []string {
	names := make([]string, 0, len(ps))
	for _, p := range ps {
		names = append(names, p.name)
	}
	return names
}

// sweepSkips counts the hourly runs in a row that didn't reach every phase.
var sweepSkips = store.Item{PK: "ONCE", SK: "sweep-skipped"}

type sweepSkipRuns struct {
	Runs int `json:"runs"`
}

// sweepSkipped logs the phases a run didn't reach, and how many runs in a
// row have skipped some: once is a warning, two or more an error. A run that
// reaches them all clears the count. ctx is the request's own, past the run's
// deadline, so the write still has its 2 seconds.
func (s *Server) sweepSkipped(ctx context.Context, skipped []string) {
	if len(skipped) == 0 {
		if _, _, err := s.KV.Delete(ctx, sweepSkips.PK, sweepSkips.SK); err != nil {
			s.log().WarnContext(ctx, "sweep: the count of skipped runs not cleared", logerr.Err(err))
		}
		return
	}
	var c sweepSkipRuns
	if _, err := getDoc(ctx, s.KV, sweepSkips.PK, sweepSkips.SK, &c); err != nil && !errors.Is(err, errNotFound) {
		s.log().WarnContext(ctx, "sweep: the count of skipped runs not read", logerr.Err(err))
	}
	c.Runs++
	if err := putDoc(ctx, s.KV, sweepSkips, c, store.Cond{}); err != nil {
		s.log().WarnContext(ctx, "sweep: the count of skipped runs not kept", logerr.Err(err))
	}
	level := slog.LevelWarn
	if c.Runs >= 2 {
		level = slog.LevelError
	}
	s.log().Log(ctx, level, "sweep: out of time, the rest waits for the next run", slog.Any("skipped", skipped), slog.Int("runs_in_a_row", c.Runs))
}

// sweepLast is the time the hourly sweep leaves before its function's own
// deadline, to answer; sweepFloor the least time left to start a phase.
const (
	sweepLast  = 2 * time.Second
	sweepFloor = 3 * time.Second
)

// sweepRun is the hourly sweep's own context: its function's deadline less
// sweepLast, so a call still waiting when time runs out is ended and its
// phase logs it, and the sweep answers. With no deadline (a test, a local
// run), the request's own context.
func sweepRun(ctx context.Context) (context.Context, context.CancelFunc) {
	if d, ok := ctx.Deadline(); ok {
		return context.WithDeadline(ctx, d.Add(-sweepLast))
	}
	return context.WithCancel(ctx)
}

type sweepPhase struct {
	name string
	run  func(context.Context)
}

// sweepPhases are the hourly sweep's phases in the order they run. What ends
// something comes first, each phase small or bounded by what's waiting:
// purchase cards and tokens past their case, telling KIFF of sign-outs it
// missed (a session that ended must not stay live at KIFF behind a slow
// phase), revoking sign-ins no live grant uses, deleting screenshots left and
// vendors' answers past their time. Ending grants comes after them: a grant
// past its deadline is refused at use whether or not its record is ended yet. Ending grants sets ended, and an error
// there sets err, which stops the run.
func (s *Server) sweepPhases(ended *int, err *error) []sweepPhase {
	return []sweepPhase{
		// Purchase cards past their case, or that planque has no record of; and
		// whether the cards' own five-minute sweep runs at all.
		{"cards", func(ctx context.Context) {
			s.checkCardsSweep(ctx)
			if canceled, err := s.sweepCards(ctx); err != nil {
				s.log().WarnContext(ctx, "sweep: purchase cards not all checked", logerr.Err(err))
			} else if canceled > 0 {
				s.log().InfoContext(ctx, "sweep canceled purchase cards", slog.Int("canceled", canceled))
			}
		}},
		// Purchase tokens past their case, revoked.
		{"tokens", func(ctx context.Context) {
			if revoked, err := s.sweepTokens(ctx); err != nil {
				s.log().WarnContext(ctx, "sweep: purchase tokens not all revoked", logerr.Err(err))
			} else if revoked > 0 {
				s.log().InfoContext(ctx, "sweep revoked purchase tokens", slog.Int("revoked", revoked))
			}
		}},
		// Sign-outs KIFF didn't take when they happened, sent again.
		{"sign-outs", func(ctx context.Context) {
			if told, err := s.tellAgain(ctx); err != nil {
				s.log().WarnContext(ctx, "sweep: sign-outs not told again", logerr.Err(err))
			} else if told > 0 {
				s.log().InfoContext(ctx, "sweep told sign-outs to KIFF", slog.Int("told", told))
			}
		}},
		// Sign-ins kept for another connection that no live grant uses now.
		{"kept sign-ins", func(ctx context.Context) {
			if revoked, err := s.SweepKept(ctx); err != nil {
				s.log().WarnContext(ctx, "sweep: kept sign-ins not all revoked yet", logerr.Err(err))
			} else if revoked > 0 {
				s.log().InfoContext(ctx, "sweep revoked kept sign-ins", slog.Int("revoked", revoked))
			}
		}},
		// Screenshots an unpair, a re-pairing or a disconnect couldn't delete.
		{"chrome screenshots", func(ctx context.Context) {
			if done, err := s.sweepChromeShots(ctx); err != nil {
				s.log().WarnContext(ctx, "sweep: chrome screenshots not all deleted yet", logerr.Err(err))
			} else if done > 0 {
				s.log().InfoContext(ctx, "sweep deleted chrome screenshots left", slog.Int("cleanups", done))
			}
		}},
		// Vendors' answers past answerTTL: each record keeps its outcome alone.
		{"answers", func(ctx context.Context) {
			if dropped, err := s.SweepAnswers(ctx); err != nil {
				s.log().WarnContext(ctx, "sweep: answers not all dropped yet", logerr.Err(err))
			} else if dropped > 0 {
				s.log().InfoContext(ctx, "sweep dropped answers", slog.Int("dropped", dropped))
			}
		}},
		// Ending grants runs again in the second pass if its share cut it, so
		// what it ended adds up.
		{"grants", func(ctx context.Context) {
			n, e := s.Sweep(ctx)
			*ended += n
			*err = e
		}},
		{"door events", func(ctx context.Context) {
			if _, err := s.deliverEvents(ctx); err != nil {
				s.log().WarnContext(ctx, "sweep: door events pending", "err", logerr.Text(err))
			}
		}},
		{"undone subscriptions", func(ctx context.Context) {
			if _, err := s.cleanTriggers(ctx); err != nil {
				s.log().WarnContext(ctx, "sweep: undone subscriptions not deleted yet", "err", logerr.Text(err))
			}
		}},
		{"unconfirmed subscriptions", func(ctx context.Context) {
			if _, err := s.sweepUnconfirmed(ctx); err != nil {
				s.log().WarnContext(ctx, "sweep: unconfirmed subscriptions not all removed yet", "err", logerr.Text(err))
			}
		}},
		// Whether every secret planque's settings name can still be read.
		{"secrets", func(ctx context.Context) { s.checkSecrets(ctx) }},
		// Once, and last: the answers kept before answerTTL, dropped or given
		// their expiry. Its writes can wait on a throttled key, so it runs after
		// the sweep's own work, which a slow clean-up never holds up.
		{"stored answers", func(ctx context.Context) {
			if _, _, err := s.CleanStoredAnswers(ctx); err != nil {
				s.log().WarnContext(ctx, "sweep: the one-time clean-up of stored answers waits for the next sweep", logerr.Err(err))
			}
		}},
	}
}

// sweepCardsSoon is the purchase cards' own sweep, on a schedule of its own
// (every 5 minutes, deploy/aws.sh): a case's unused card is canceled within
// minutes of its window, not at the next hourly sweep (30 Nov, a test
// purchase: an unused card stayed active past its window). It lists every
// active card at Stripe, on the platform and each account, so only the
// schedule's own event runs it (lambda.Scheduled): anyone else gets a 404
// with nothing sent, and runs come at least cardsSweepFloor apart, so it
// never takes Stripe's rate a purchase's card needs.
func (s *Server) sweepCardsSoon(w http.ResponseWriter, r *http.Request) {
	if !lambda.Scheduled(r.Context()) {
		http.NotFound(w, r)
		return
	}
	if !s.cardsSweepDue(r.Context()) {
		writeJSON(w, http.StatusOK, map[string]any{"skipped": true})
		return
	}
	canceled, err := s.sweepCards(r.Context())
	if err != nil {
		s.log().WarnContext(r.Context(), "sweep: purchase cards not all checked", logerr.Err(err))
	}
	revoked, terr := s.sweepTokens(r.Context())
	if terr != nil {
		s.log().WarnContext(r.Context(), "sweep: purchase tokens not all revoked", logerr.Err(terr))
	}
	if canceled > 0 || revoked > 0 {
		s.log().InfoContext(r.Context(), "sweep: purchase cards and tokens ended", slog.Int("canceled", canceled), slog.Int("revoked", revoked))
	}
	// After its own work, within what's left of the run: how many live
	// browser grants have no site list, counts only, once an hour (unlisted.go).
	s.logUnlisted(r.Context())
	s.readAhead(r.Context())
	writeJSON(w, http.StatusOK, map[string]int{"canceled": canceled, "revoked": revoked})
}

// aheadWithin bounds each provider's read ahead, so the schedule's run ends in its time.
const aheadWithin = 20 * time.Second

// readAhead has each provider read the lists behind the page of apps now, while nobody waits for them. One that fails leaves
// what was kept, and is said.
func (s *Server) readAhead(ctx context.Context) {
	for id, p := range s.Connectors {
		a, ok := p.(connector.Ahead)
		if !ok {
			continue
		}
		began := time.Now()
		within, cancel := context.WithTimeout(ctx, aheadWithin)
		newApps, err := a.ReadAhead(within)
		cancel()
		if err != nil {
			s.log().WarnContext(ctx, "a provider's apps not read ahead", slog.String("provider", id), logerr.Err(err))
			continue
		}
		s.log().InfoContext(ctx, "a provider's apps read ahead", slog.String("provider", id), slog.Int64("ms", time.Since(began).Milliseconds()))
		// Each is open to everybody from now on, unless it's an account that holds its person's own money: which it is, a
		// person says (moneyAccounts). Nothing in the provider's list tells.
		for _, app := range newApps {
			s.log().WarnContext(ctx, "an app is newly listed, and nobody has judged it", slog.String("provider", id), slog.String("app", app))
		}
	}
}

// cardsSweepFloor is the least time between two runs of the cards' sweep.
const cardsSweepFloor = 60 * time.Second

// cardsSweepRun is when the cards' sweep last ran.
type cardsSweepRun struct {
	At time.Time `json:"at"`
}

// cardsSweepDue says the cards' sweep may run now, and takes the run: the
// last one was at least cardsSweepFloor ago, and this one is written first,
// on the version read, so two at once run once. A record unread, or a run
// not taken for any reason but another run's, runs none and says why in the
// log: a sweep that skips every time must show (3 Dec, a test purchase: an
// unused card outlived its window with no sign of why).
func (s *Server) cardsSweepDue(ctx context.Context) bool {
	var last cardsSweepRun
	it, err := getDoc(ctx, s.KV, pkIssuing, skCardsSweep, &last)
	cond := store.Cond{NotExists: true}
	switch {
	case errors.Is(err, errNotFound):
	case err != nil:
		s.log().WarnContext(ctx, "sweep: the cards' sweep skipped: its last run couldn't be read", logerr.Err(err))
		return false
	case s.now().Sub(last.At) < cardsSweepFloor:
		return false // another run, under a minute ago
	default:
		cond = store.Cond{Ver: &it.Ver}
	}
	err = putDoc(ctx, s.KV, store.Item{PK: pkIssuing, SK: skCardsSweep, Ver: it.Ver + 1}, cardsSweepRun{At: s.now().UTC()}, cond)
	switch {
	case err == nil:
		return true
	case errors.Is(err, store.ErrCondition):
		return false // another run took it first
	}
	s.log().WarnContext(ctx, "sweep: the cards' sweep skipped: its run couldn't be written", logerr.Err(err))
	return false
}

// cardsSweepLate is how long the cards' own sweep may go without a run
// before the hourly sweep says so: three of its five-minute runs.
const cardsSweepLate = 15 * time.Minute

// checkCardsSweep is the hourly sweep's check that the cards' own sweep
// runs: none on record, or none for cardsSweepLate, is logged as an alert
// (its five-minute schedule is made only by deploy/aws.sh up, never by a
// deploy of the code, so a schedule that's missing or failing shows here
// within the hour). It changes nothing; the hourly sweep cancels the cards
// itself all the same. It answers whether the alert was logged.
func (s *Server) checkCardsSweep(ctx context.Context) bool {
	if s.Issuing == nil {
		return false
	}
	var last cardsSweepRun
	_, err := getDoc(ctx, s.KV, pkIssuing, skCardsSweep, &last)
	switch {
	case errors.Is(err, errNotFound):
		s.log().ErrorContext(ctx, "issuing alert: the cards' sweep has never run: is its schedule there? (deploy/aws.sh up makes it)")
		return true
	case err != nil:
		return false // the record unread says nothing of the schedule
	case s.now().Sub(last.At) > cardsSweepLate:
		s.log().ErrorContext(ctx, "issuing alert: the cards' sweep hasn't run for 15 minutes: is its schedule there? (deploy/aws.sh up makes it)", slog.Time("last", last.At))
		return true
	}
	return false
}

const skCardsSweep = "CARDSSWEEP"

// sweepAnswersOnce runs only the one-time clean-up of the answers kept
// before answerTTL (CleanStoredAnswers), at its own pace and budget: a
// schedule can call it more often than the hourly sweep until it logs
// "stored answers cleaned once" (14 Nov: about 5,700 records left at one
// sweep an hour). Once done, it does nothing; done says so.
//
// Only a schedule's own event runs it, as the hourly sweep: anyone else gets a 404.
func (s *Server) sweepAnswersOnce(w http.ResponseWriter, r *http.Request) {
	if !lambda.Scheduled(r.Context()) {
		http.NotFound(w, r)
		return
	}
	dropped, indexed, err := s.CleanStoredAnswers(r.Context())
	if err != nil {
		s.log().WarnContext(r.Context(), "sweep: the one-time clean-up of stored answers waits for the next sweep", logerr.Err(err))
	}
	_, done, _ := s.KV.Get(r.Context(), onceAnswers.PK, onceAnswers.SK)
	writeJSON(w, http.StatusOK, map[string]any{"dropped": dropped, "indexed": indexed, "done": done})
}
