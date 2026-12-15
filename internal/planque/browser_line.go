package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/browserpool"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// The line (docs/browser-scale-out.md, sections 3 and 8), with browser holds on (Server.BrowserHolds). A hosted
// session that can't start now (a site's lease is held, or no task is ready) is refused browser_busy with nothing
// sent, as before, and keeps a place in planque's store, keyed by its grant: the grant's next call takes the place it
// had, so a retry never goes to the back. The line takes accounts in turn: one place for each waiting account, then
// round again, each account's own in arrival order. A place is taken only after KIFF's check says the account's
// credits cover it and the account's places already waiting (POST /v1/browser/holds/check), under the account's
// lock, so places an account adds are bounded by its credits, never by how often it asks. Only those checked places
// count as waiting, in the count the pool's setter is asked for (browser_pool.go). A place lapses at twice its
// retry_after, so a taf that stopped calling frees it.
//
// A place says nothing of another account: its number is a count across every account, and the wait is said as a
// wait for a browser, never as a site another account holds.

// lineReasonWaiting is a wait for a browser: a site's turn or a task.
const lineReasonWaiting = "waiting"

// The line's records: places (WAIT#<grant>) and each account's check lock (LOCK#<tenant>), under one key.
const pkLine = "BROWSERLINE"

func skLinePlace(grant string) string { return "WAIT#" + grant }
func skLineLock(tenant string) string { return "LOCK#" + tenant }

var (
	// lineRetryLeast and lineRetryMost bound the retry_after a place is told:
	// a busy attempt still counts toward a Card's daily count
	// (d-2026-11-29-busy-counts), so a retry should be one worth making.
	lineRetryLeast = 20 * time.Second
	lineRetryMost  = 120 * time.Second
	// lineLockFor is how long an account's check lock holds, if its holder
	// never frees it.
	lineLockFor = 10 * time.Second
)

// linePlace is a session's place in the line.
type linePlace struct {
	Grant  string `json:"grant"`
	Tenant string `json:"tenant"`
	// Sites are the lease domains it waits for; Task, that it waits for a
	// task too (the worker had none ready).
	Sites []string `json:"sites,omitempty"`
	Task  bool     `json:"task,omitempty"`
	// Bound is the hold it will ask for at its lease, in seconds: what KIFF's
	// check counted for it.
	Bound  int64 `json:"bound"`
	Joined int64 `json:"joined"`
}

// lineWait is a session refused busy, in the line: its place (1 for first)
// and when to try again. It is errBrowserBusy to every caller.
type lineWait struct {
	Place int
	Retry time.Duration
	// Reason is why it waits, for the words: browser.ReasonSettling while a
	// fresh task gets ready, else "waiting".
	Reason string
}

func (w *lineWait) Error() string {
	return "waiting for a browser: " + strconv.Itoa(w.Place) + " in line"
}

func (w *lineWait) Is(target error) bool { return target == errBrowserBusy }

type lineGrantKey struct{}

// withLineGrant names the grant a hosted session is for, so its place in the
// line is found again at its next call. Only planque's own record names it.
func withLineGrant(ctx context.Context, grant string) context.Context {
	return context.WithValue(ctx, lineGrantKey{}, grant)
}

func lineGrantOf(ctx context.Context) string {
	g, _ := ctx.Value(lineGrantKey{}).(string)
	return g
}

// lineOrder is the line in turn order: accounts in the order of their
// longest-waiting place, one place each a round, each account's own places
// in the order they joined.
func lineOrder(places []linePlace) []linePlace {
	sorted := slices.Clone(places)
	slices.SortStableFunc(sorted, func(a, b linePlace) int {
		return cmp.Or(cmp.Compare(a.Joined, b.Joined), cmp.Compare(a.Grant, b.Grant))
	})
	var tenants []string
	byTenant := map[string][]linePlace{}
	for _, p := range sorted {
		if _, ok := byTenant[p.Tenant]; !ok {
			tenants = append(tenants, p.Tenant)
		}
		byTenant[p.Tenant] = append(byTenant[p.Tenant], p)
	}
	out := make([]linePlace, 0, len(sorted))
	for round := 0; len(out) < len(sorted); round++ {
		for _, t := range tenants {
			if round < len(byTenant[t]) {
				out = append(out, byTenant[t][round])
			}
		}
	}
	return out
}

// lineTurn reports whether grant's session may try to start now, and its
// place: not while a place ahead of it waits for one of its sites, nor while
// spare or more places ahead of it wait for a task. A grant with no place is
// behind every place there is.
func lineTurn(order []linePlace, grant string, domains []string, spare int) (bool, int) {
	idx := slices.IndexFunc(order, func(p linePlace) bool { return p.Grant == grant })
	if idx < 0 {
		idx = len(order)
	}
	tasksAhead := 0
	for _, p := range order[:idx] {
		for _, d := range p.Sites {
			if slices.Contains(domains, d) {
				return false, idx + 1
			}
		}
		if p.Task {
			tasksAhead++
		}
	}
	return tasksAhead < max(spare, 1), idx + 1
}

// lineRead is the line's live places.
func (s *Server) lineRead(ctx context.Context, now time.Time) ([]linePlace, error) {
	items, err := s.KV.Query(ctx, pkLine, skLinePlace(""))
	if err != nil {
		return nil, err
	}
	var out []linePlace
	for _, it := range items {
		var p linePlace
		if it.Lease <= now.UnixMilli() || json.Unmarshal(it.Doc, &p) != nil || p.Grant == "" {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// lineRetry is when a place should try again: the wait it was told, at
// least lineRetryLeast for each place ahead of it in turn, within the bounds.
func lineRetry(place int, left time.Duration) time.Duration {
	return min(max(left, lineRetryLeast*time.Duration(max(place-1, 1))), lineRetryMost)
}

// lineJoin keeps grant's place in the line and answers it as a *lineWait. A
// grant with a place keeps it; one with none takes one only once KIFF's
// check says the account's credits cover it with the account's places
// already waiting, under the account's lock: a refusal, or no answer, is a
// *creditsRefusal, and it never joins.
func (s *Server) lineJoin(ctx context.Context, tenant, grant string, domains []string, until time.Time, task bool, left time.Duration) error {
	now := s.now()
	places, err := s.lineRead(ctx, now)
	if err != nil {
		return err
	}
	var mine *linePlace
	for i := range places {
		if places[i].Grant == grant {
			mine = &places[i]
		}
	}
	joined := mine == nil
	if joined {
		if err := s.lineCheck(ctx, tenant, places, holdBound(now, until)); err != nil {
			return err
		}
		mine = &linePlace{Grant: grant, Tenant: tenant, Bound: holdBound(now, until), Joined: now.UnixMilli()}
		places = append(places, *mine)
	}
	mine.Sites, mine.Task = domains, task
	_, place := lineTurn(lineOrder(places), grant, nil, 1)
	wait := &lineWait{Place: place, Retry: lineRetry(place, left)}
	doc, err := json.Marshal(mine)
	if err != nil {
		return err
	}
	keep := now.Add(2 * wait.Retry)
	if err := s.KV.Put(ctx, store.Item{PK: pkLine, SK: skLinePlace(grant), Doc: doc, Lease: keep.UnixMilli(), TTL: keep.Add(time.Hour).Unix()}, store.Cond{}); err != nil {
		return err
	}
	if joined {
		// A new place may need a task: the setter's count adds the line.
		s.askPool(ctx)
	}
	return wait
}

// lineCheck asks KIFF whether tenant's credits cover a session of bound
// seconds with its places already waiting, under the account's lock, so
// asks at the same moment can't each pass against the same credits.
func (s *Server) lineCheck(ctx context.Context, tenant string, places []linePlace, bound int64) error {
	now := s.now()
	lock, found, err := s.KV.Get(ctx, pkLine, skLineLock(tenant))
	if err != nil {
		return err
	}
	next := store.Item{PK: pkLine, SK: skLineLock(tenant), Doc: []byte("{}"), Ver: lock.Ver + 1,
		Lease: now.Add(lineLockFor).UnixMilli(), TTL: now.Add(time.Hour).Unix()}
	cond := store.Cond{NotExists: true}
	if found {
		cond = store.Cond{Ver: &lock.Ver, LeaseFreeAt: now.UnixMilli()}
	}
	if err := s.KV.Put(ctx, next, cond); errors.Is(err, store.ErrCondition) {
		// Another of the account's sessions is being checked: this one waits
		// its turn to be counted, with no place yet.
		return &lineWait{Place: len(places) + 1, Retry: lineRetryLeast}
	} else if err != nil {
		return err
	}
	defer func() {
		ver := next.Ver
		_ = s.KV.Put(context.WithoutCancel(ctx), store.Item{PK: pkLine, SK: skLineLock(tenant), Doc: []byte("{}"), Ver: ver + 1,
			TTL: now.Add(time.Hour).Unix()}, store.Cond{Ver: &ver})
	}()
	// Read again under the lock: a place another call of the account wrote
	// just before counts too.
	if fresh, err := s.lineRead(ctx, now); err == nil {
		places = fresh
	}
	bounds := []int64{bound}
	for _, p := range places {
		if p.Tenant == tenant {
			bounds = append(bounds, p.Bound)
		}
	}
	cctx, cancel := context.WithTimeout(ctx, browserHoldWait)
	defer cancel()
	key, err := s.connectorKey(cctx, tenant)
	if err != nil {
		s.log().WarnContext(ctx, "browser line: the connector key couldn't be opened", logerr.Err(err))
		return &creditsRefusal{why: holdUnavailable}
	}
	err = s.KIFF.CheckBrowserHolds(cctx, key, bounds)
	if cr := (*kiff.CreditsRefused)(nil); errors.As(err, &cr) {
		return &creditsRefusal{why: cmp.Or(cr.Why, holdUnavailable)}
	}
	if err != nil {
		// No answer is never credit.
		s.log().WarnContext(ctx, "browser line: KIFF's check didn't answer", logerr.Err(err))
		return &creditsRefusal{why: holdUnavailable}
	}
	return nil
}

// lineLeave takes grant's place out once its session has its lease.
func (s *Server) lineLeave(ctx context.Context, grant string) {
	if grant == "" {
		return
	}
	if _, _, err := s.KV.Delete(ctx, pkLine, skLinePlace(grant)); err != nil {
		s.log().WarnContext(ctx, "browser line: a place wasn't taken out", logerr.Err(err))
	}
}

// lineWaiting counts the line's live places: the sessions waiting that the
// pool's count adds.
func (s *Server) lineWaiting(ctx context.Context, now time.Time) int {
	if !s.BrowserHolds {
		return 0
	}
	places, err := s.lineRead(ctx, now)
	if err != nil {
		return 0
	}
	return len(places)
}

// takeInLine takes a session's lease for grant in its turn: a session whose
// turn hasn't come, or that finds a site or the account's credits taken,
// keeps its place and is refused busy with it.
func (s *Server) takeInLine(ctx context.Context, tenant, grant string, sites []string, until time.Time) (*browserLease, time.Duration, error) {
	now := s.now()
	domains := leaseDomains(sites)
	places, err := s.lineRead(ctx, now)
	if err != nil {
		return nil, 0, err
	}
	running, err := browserpool.Running(ctx, s.KV, now)
	if err != nil {
		running = 0
	}
	if ok, _ := lineTurn(lineOrder(places), grant, domains, browserpool.Spare(running)); !ok {
		return nil, 0, s.lineJoin(ctx, tenant, grant, domains, until, false, lineRetryLeast)
	}
	l, left, err := s.takeBrowserSlot(ctx, tenant, sites, until)
	if errors.Is(err, errBrowserBusy) {
		return nil, 0, s.lineJoin(ctx, tenant, grant, domains, until, false, left)
	}
	if err != nil {
		return nil, left, err
	}
	if err := s.holdCredits(ctx, l, tenant, s.now(), until, ""); err != nil {
		s.dropBrowserLease(context.WithoutCancel(ctx), l)
		return nil, 0, err
	}
	// Its place becomes its record in the pool, once its credits are held.
	s.lineLeave(ctx, grant)
	s.poolRun(ctx, l, until)
	l.LineGrant, l.LineSites, l.LineUntil = grant, domains, until.UnixMilli()
	return l, 0, nil
}

// lineNoTask puts a session the worker had no task ready for back in the
// line, waiting for a task: its lease is dropped by its caller.
func (s *Server) lineNoTask(ctx context.Context, l *browserLease, retry time.Duration, reason string) error {
	if !s.BrowserHolds || l == nil || l.LineGrant == "" {
		return nil
	}
	err := s.lineJoin(ctx, l.Tenant, l.LineGrant, l.LineSites, time.UnixMilli(l.LineUntil), true, retry)
	if w := (*lineWait)(nil); errors.As(err, &w) {
		w.Reason = reason
	}
	return err
}

// lineRefusal answers a session waiting in the line: browser_busy, nothing
// sent, with its place, why it waits, and when to try again.
func lineRefusal(w *lineWait) map[string]any {
	secs := int((w.Retry + time.Second - 1) / time.Second)
	r := browserRefusal(browser.CodeBrowserBusy, "waiting for a browser: "+ordinal(w.Place)+" in line; nothing was sent; try again in about "+strconv.Itoa(secs)+" seconds", false)
	sc := r["structuredContent"].(map[string]any)
	sc["retry_after"] = secs
	sc["place"] = w.Place
	sc["reason"] = cmp.Or(w.Reason, lineReasonWaiting)
	return r
}

// ordinal is n as "1st", "2nd", "3rd", "4th"…
func ordinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return strconv.Itoa(n) + suffix
}
