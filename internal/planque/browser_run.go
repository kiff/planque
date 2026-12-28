package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/browserpool"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// One browser session per run. The hosted worker serves one session in a
// task's life (browser_settle.go), so a session that ended with each call
// cost a task per call: a run's open ended its task, and the run's next
// call, often minutes later once the person had approved it, met no ready
// task ("settling") or a fresh browser with none of the open's state. The
// pool record lived only as long as the call, so the count could also fall
// between the calls (browser_pool.go).
//
// So a call made in a run (the permit's run, as KIFF signs it) keeps its
// session past the call, for the run's next call, up to browserRunKeep
// after it ends:
//
//   - the worker is asked to keep the session that long however idle
//     (browser.Keeper), which also says it's still there;
//   - the session rests, its sites given back (browser_rest.go): another
//     taf's call goes to the same shop while this one waits;
//   - the account's lease is held for that window (holdBrowserLease). Its
//     credits aren't: the call's own hold settles at
//     the call's end, at the seconds from its lease to then, and the run's
//     next call holds its own. The person's wait between calls, and the keep
//     after the last one, are never charged (the owner's browser-minute rate:
//     the browser's own use, from each call's lease to its end, rounded once
//     per run);
//   - its pool record stays live for the window and its task is protected
//     for it, so the count can't fall under it (poolKeep);
//   - the grant's record names the run, the session, the lease and the
//     sign-in version it started from.
//
// The run's next call takes that record and resumes the session at the task
// that holds it, if the fence the worker started it with is the one the call
// would start with now (runFence): no new start, its sites taken again and its own seconds' hold.
// While another session is on one of them the call is answered busy, or waits when its owner
// approved it, and the session stays kept. It keeps it again at its end. Any other call of the grant (another run, a call in no run, a
// pay, a hand-over, the owner's sign-in view) ends the kept session first:
// closed, its sign-ins sealed over the version it started from
// and its lease freed; it holds no credits by then.
// A session the worker no longer has is let go the same way, without a
// close, and the call starts afresh, as every call did before.
//
// A run that makes no call for browserRunKeep lets its session go by
// itself: the worker ends it once the keep is past and it's idle, and the
// lease and the pool record lapse. Nothing is charged for it: no hold was
// open. Its sign-ins were sealed as it went to rest, so the grant's next
// session starts from them; with a worker that rests no session they're the
// version before its run's, as after a lost close.
//
// A call whose session holds a send the person wasn't handed isn't kept:
// it's closed at the call's end, which fails that send, as before.

// browserRunKeep is how long a run's session is kept past each of its
// calls: the person's approval window (5 minutes), and a minute for the
// call after it. It's within what the worker keeps (browser.HoldWindow)
// and the setter protects (browsersetter.LongestProtect).
const browserRunKeep = 6 * time.Minute

// skRunKeep is the grant's kept run session: one at a time.
func skRunKeep(grant string) string { return "BROWSERRUN#" + grant }

// runKeep is a run's session kept between its calls.
type runKeep struct {
	Run     string        `json:"run"`
	Session string        `json:"session"`
	Lease   *browserLease `json:"lease"`
	// From is the version of the grant's sign-ins the session started from:
	// its close seals only over that.
	From int64 `json:"from"`
	// Sent is each host planque's calls sent the session to, with the time
	// before the latest call that loaded a page there (browser.Paced.Sent),
	// across the run's calls: a resumed handle knows only its own call's.
	// None once the session rests: its pace is handed on by then.
	Sent  browser.Pace `json:"sent,omitempty"`
	Until time.Time    `json:"until"`
	// Fence is the digest of the session's start fence (runFence): a call
	// whose own differs doesn't resume it.
	Fence string `json:"fence"`
	// Read is whose sign-ins the session reads with (read_session.go), as
	// its calls so far left it: the run's next call reads with the same.
	Read string `json:"read,omitempty"`
}

// readSession is whose sign-ins k's session reads with: readNone only when
// its calls said so, so a session kept before the mark reads as the
// person's.
func (k *runKeep) readSession() string {
	if k.Read == readNone {
		return readNone
	}
	return readPerson
}

// runFence is the digest of what the worker fences a session with from its
// start: its sites, page hosts, downloads, held sends and
// Global Privacy Control. A kept session is resumed only by a call that
// would start one with exactly these, so a site the owner took off, or any
// other change to the fence, ends the kept session and the call starts one
// with the fence as it is now.
func runFence(st browser.Start) string {
	b, _ := json.Marshal(struct {
		Sites, PageHosts          []string
		Downloads, HoldSends, GPC bool
	}{st.Sites, st.PageHosts, st.Downloads, st.HoldSends, st.GPC})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// runSession is a run's session resumed for one of its calls.
type runSession struct {
	sess browser.Session
	keep *runKeep
}

// keepsRun says a call made under p keeps its session for its run: a call
// in a run, on a worker that resumes sessions.
func (s *Server) keepsRun(p permit.Permit) bool {
	if p.Run == "" || s.Browser == nil {
		return false
	}
	_, ok := s.Browser.(browser.Resumer)
	return ok
}

// takeRunKeep takes the grant's kept run session out of the store: the one
// call whose delete finds it owns it from there.
func (s *Server) takeRunKeep(ctx context.Context, g *Grant) *runKeep {
	it, found, err := s.KV.Delete(ctx, tenantPK(g.Tenant), skRunKeep(g.ID))
	if err != nil || !found {
		return nil
	}
	var k runKeep
	if json.Unmarshal(it.Doc, &k) != nil || k.Lease == nil || k.Session == "" {
		return nil
	}
	return &k
}

// resumeRun is the session p's run kept, for this call: nil when the run
// kept none, or the one kept was another run's, or lapsed, or was started
// with another fence than this call's (runFence), or is gone from the
// worker. Whatever was kept and isn't resumed is ended first, but for one
// whose sites another session is on: it stays kept as it was, and the call
// is refused (errBrowserBusy) with how long that session may take.
func (s *Server) resumeRun(ctx context.Context, g *Grant, p permit.Permit, fence string) (*runSession, time.Duration, error) {
	k := s.takeRunKeep(ctx, g)
	if k == nil {
		return nil, 0, nil
	}
	if !s.keepsRun(p) || k.Run != p.Run || !s.now().Before(k.Until) || k.Fence != fence {
		s.endRun(ctx, g, k)
		return nil, 0, nil
	}
	var sess browser.Session
	err := errors.New("the worker resumes no session")
	if r, ok := s.Browser.(browser.Resumer); ok {
		sess, err = r.Resume(ctx, k.Session)
	}
	if err == nil {
		// Kept again for the call, which also says the worker still has it.
		if kp, ok := sess.(browser.Keeper); !ok {
			err = errors.New("the worker keeps no session")
		} else {
			err = kp.Keep(ctx, s.now().Add(browserRunKeep))
		}
	}
	if err != nil {
		s.log().InfoContext(ctx, "a run's kept browser session is gone: the call starts afresh", slog.String("grant", g.ID), logerr.Err(err))
		s.dropBrowserLease(context.WithoutCancel(ctx), k.Lease)
		return nil, 0, nil
	}
	left, err := s.untilFree(ctx, s.waitEnd(ctx, p), func() (time.Duration, error) { return s.retakeSites(ctx, k.Lease, s.callLeaseUntil(ctx)) })
	if errors.Is(err, errBrowserBusy) {
		if s.putRunKeep(context.WithoutCancel(ctx), g, k) != nil {
			s.endRun(ctx, g, k)
		}
		// It takes no place in the line, and is told the line's wait: the
		// other session's lease is the most it may take, far past a call.
		return nil, lineRetry(1, left), err
	} else if err != nil {
		s.endRun(ctx, g, k)
		return nil, 0, err
	}
	// The call's own seconds are held, as a fresh call's are: the kept
	// session held none while it waited. KIFF refusing them ends the run's
	// session, and the call's own lease is refused for credits, as any is.
	if s.BrowserHolds {
		if err := s.holdCredits(ctx, k.Lease, g.Tenant, s.now(), s.callLeaseUntil(ctx), ""); err != nil {
			s.endRun(ctx, g, k)
			return nil, 0, nil
		}
	}
	if err := s.wakeSession(ctx, sess, k.Lease, s.now().Add(browserRunKeep)); err != nil {
		s.log().WarnContext(ctx, "a run's kept browser session didn't wake: the call starts afresh", slog.String("grant", g.ID), logerr.Err(err))
		s.endRun(ctx, g, k)
		return nil, 0, nil
	}
	return &runSession{sess: sess, keep: k}, 0, nil
}

// putRunKeep keeps k as the grant's kept run session, unless it keeps one.
func (s *Server) putRunKeep(ctx context.Context, g *Grant, k *runKeep) error {
	return putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skRunKeep(g.ID), Ver: 1, TTL: k.Until.Add(time.Hour).Unix()}, k, store.Cond{NotExists: true})
}

// endRunOf ends the grant's kept run session, if any: before a start that
// doesn't resume it (a pay, a hand-over, the sign-in view), so it starts
// from the sign-ins the run's session ended with.
func (s *Server) endRunOf(ctx context.Context, g *Grant) {
	if k := s.takeRunKeep(ctx, g); k != nil {
		s.endRun(ctx, g, k)
	}
}

// endRunWithSites ends the grant's kept run session where it still holds its
// sites: one kept by a worker that rests none, or kept before the worker
// could. By the kept one's own lease, never by what the worker can do now: a
// product read of the same run would be refused for its own browser.
func (s *Server) endRunWithSites(ctx context.Context, g *Grant) {
	var k runKeep
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skRunKeep(g.ID), &k); err != nil || k.Lease == nil || k.Lease.Rests != nil {
		return
	}
	s.endRunOf(ctx, g)
}

// endIdleRun ends one of tenant's kept run sessions, the one that has waited
// longest, for a call that finds the account at its cap: its sign-ins are
// sealed as at any end, and its run's next call starts from them. Only one
// that rests is ended: it's between two calls. A send that waits for its
// person isn't among them (send_hand.go).
func (s *Server) endIdleRun(ctx context.Context, tenant string) bool {
	items, err := s.KV.Query(ctx, tenantPK(tenant), skRunKeep(""))
	if err != nil {
		s.log().WarnContext(ctx, "an account's kept browser sessions weren't read", logerr.Err(err))
		return false
	}
	type kept struct {
		grant string
		until time.Time
	}
	var idle []kept
	for _, it := range items {
		var k runKeep
		if json.Unmarshal(it.Doc, &k) == nil && k.Lease != nil && k.Lease.Rests != nil {
			idle = append(idle, kept{strings.TrimPrefix(it.SK, skRunKeep("")), k.Until})
		}
	}
	slices.SortFunc(idle, func(a, b kept) int { return a.until.Compare(b.until) })
	for _, i := range idle {
		g, err := s.loadGrant(ctx, tenant, i.grant)
		if err != nil {
			continue
		}
		// Its run's own call may have taken it since: then it's at work.
		if k := s.takeRunKeep(ctx, g); k != nil {
			s.endRun(ctx, g, k)
			return true
		}
	}
	return false
}

// endRun closes k's session at its task, seals its sign-ins over the
// version it started from and frees its lease; one the worker no longer
// has is only let go.
func (s *Server) endRun(ctx context.Context, g *Grant, k *runKeep) {
	ctx = context.WithoutCancel(ctx)
	defer s.dropBrowserLease(ctx, k.Lease)
	r, ok := s.Browser.(browser.Resumer)
	if !ok {
		return
	}
	sess, err := r.Resume(ctx, k.Session)
	if err != nil {
		s.log().InfoContext(ctx, "a run's kept browser session was already gone", slog.String("grant", g.ID), logerr.Err(err))
		return
	}
	state, err := s.closeHosted(ctx, sess, k.Lease, k.Sent)
	if err != nil {
		s.log().WarnContext(ctx, "a run's kept browser session not closed", slog.String("grant", g.ID), logerr.Err(err))
		return
	}
	s.keepSessionState(ctx, g, state, &k.From, k.readSession() == readPerson, "")
}

// keepRun keeps the call's session for its run past the call (see above),
// answering whether it did. One it didn't keep is the caller's to end.
func (s *Server) keepRun(ctx context.Context, g *Grant, p permit.Permit, sess browser.Session, lease *browserLease, from int64, prev *runKeep, fence, read string, waits bool) bool {
	if !s.keepsRun(p) || lease == nil {
		return false
	}
	ctx = context.WithoutCancel(ctx)
	kp, ok := sess.(browser.Keeper)
	if !ok {
		return false
	}
	// A send held for the person and not handed to them is failed by the
	// session's close, as before; it's never kept waiting. One that the run's
	// next call may let go (own_send.go) is kept as long as it's held.
	keep := browserRunKeep
	if waits {
		keep = browser.HoldWindow
	} else if h, ok := sess.(browser.Holder); ok {
		if _, err := h.Held(ctx); err == nil {
			return false
		}
	}
	until := s.now().Add(keep)
	if err := kp.Keep(ctx, until); err != nil {
		return false
	}
	// The call's seconds settle at its end: the wait that follows is never
	// charged, so no hold stays open over it (see above).
	s.settleHolds(ctx, lease)
	sent := browser.Pace{}
	if prev != nil {
		for host, ms := range prev.Sent {
			sent[host] = ms
		}
	}
	if paced, ok := sess.(browser.Paced); ok {
		for host, ms := range paced.Sent() {
			// The latest call's time: the worker's pace must name the host
			// no earlier than the last load planque sent it to.
			sent[host] = max(sent[host], ms)
		}
	}
	state, rested, err := s.restSession(ctx, sess, lease, sent, until)
	if err != nil {
		s.log().WarnContext(ctx, "a run's browser session wasn't kept: it didn't rest", slog.String("grant", g.ID), logerr.Err(err))
		return false
	} else if rested {
		sent = nil
		// Sealed now, and again as it ends: a person may take an hour over a
		// yes, and what the run had there (its cart, its sign-in) is there
		// for the browser that goes on, though this one is gone.
		from = s.keepSessionState(ctx, g, state, &from, read == readPerson, "")
	}
	if err := s.holdBrowserLease(ctx, lease, until); err != nil {
		s.log().InfoContext(ctx, "a run's browser session wasn't kept: its window couldn't be held", slog.String("grant", g.ID), logerr.Err(err))
		return false
	}
	s.poolKeep(ctx, lease, until)
	if err := s.putRunKeep(ctx, g, &runKeep{Run: p.Run, Session: sess.ID(), Lease: lease, From: from, Sent: sent, Until: until.UTC(), Fence: fence, Read: read}); err != nil {
		// Another call of the grant kept its own meanwhile: this one ends.
		s.log().InfoContext(ctx, "a run's browser session wasn't kept: the grant keeps another", slog.String("grant", g.ID), logerr.Err(err))
		return false
	}
	return true
}

// poolKeep keeps l's pool record live until until, and asks the setter to
// protect its task for that long: a kept run's task is never scaled in, and
// the count never falls under it. Until the protection is confirmed the
// record reads unprotected, which also keeps the count from falling.
func (s *Server) poolKeep(ctx context.Context, l *browserLease, until time.Time) {
	if s.BrowserSetter == nil || l == nil || l.Run == "" {
		return
	}
	it, found, err := s.KV.Get(ctx, browserpool.PK, browserpool.SK(l.Run))
	if err != nil || !found {
		s.log().WarnContext(ctx, "browser pool: a kept run's record wasn't found", logerr.Attr("error", err))
		return
	}
	var d poolRunDoc
	_ = json.Unmarshal(it.Doc, &d)
	d.Protected = false
	doc, _ := json.Marshal(d)
	ver := it.Ver
	next := store.Item{PK: browserpool.PK, SK: browserpool.SK(l.Run), Doc: doc, Ver: ver + 1, Lease: until.UnixMilli(), TTL: until.Add(time.Hour).Unix()}
	if err := s.KV.Put(ctx, next, store.Cond{Ver: &ver}); err != nil {
		s.log().WarnContext(ctx, "browser pool: a kept run's record wasn't kept", logerr.Attr("error", err))
		return
	}
	l.RunUntil = until.UnixMilli()
	if d.Addr == "" {
		// Not started on a task the setter could protect: it stays
		// unprotected, which keeps the count.
		return
	}
	payload, _ := json.Marshal(browserpool.Ask{Protect: l.Run})
	actx, cancel := context.WithTimeout(ctx, poolAskTimeout)
	defer cancel()
	if _, err := s.BrowserSetter.Invoke(actx, payload); err != nil {
		s.log().WarnContext(ctx, "browser pool: a kept run's task wasn't protected", logerr.Attr("error", err))
		return
	}
	d.Protected = true
	doc, _ = json.Marshal(d)
	at := ver + 1
	_ = s.KV.Put(ctx, store.Item{PK: browserpool.PK, SK: browserpool.SK(l.Run), Doc: doc, Ver: at + 1, Lease: until.UnixMilli(), TTL: until.Add(time.Hour).Unix()}, store.Cond{Ver: &at})
}
