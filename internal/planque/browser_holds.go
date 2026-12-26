package planque

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
)

// A hosted browser session is paid in credits, 1 per browser minute, held
// at KIFF before it starts and settled once at its close (docs/
// browser-scale-out.md §8; KIFF's docs/browser-holds.md):
//
//   - at the lease, planque holds the session's whole bound, the lease's own
//     length cut to KIFF's 600 seconds, against the session's own account,
//     with that account's connector key: never an account or an amount named
//     by the taf or the call;
//   - a hold KIFF refuses, or doesn't answer, frees the lease at once and
//     refuses the session with nothing sent: no answer is never credit;
//   - at the close, each hold settles at the whole seconds the session ran,
//     from its lease to its close; a session the worker never started
//     settles at nothing. A settle that fails is settled by KIFF's sweep to
//     its bound, never to zero;
//   - a held send handed to the person keeps the session past the call's
//     lease (send_hand.go): the added window is a second hold, and a
//     hand-over KIFF won't hold isn't made.
//
// A sign-in's health check (takeBrowserSlot) and the owner's own Chrome hold
// nothing.

const (
	// browserHoldWait is how long planque waits for KIFF's hold: KIFF waits
	// at most 5 seconds on the account's credit lock, then fails closed.
	browserHoldWait = 8 * time.Second
	// browserHoldSettleWait is how long a settle may take before KIFF's sweep
	// is left to settle it.
	browserHoldSettleWait = 5 * time.Second
	// browserHoldMost is the longest bound KIFF holds, in seconds.
	browserHoldMost = 600
)

// leaseHold is one of a session's holds at KIFF: its id, its key sealed
// (a lease outlives its request in a sign-in view's record), and the
// window it pays for, from From for Bound seconds.
type leaseHold struct {
	ID      string    `json:"id"`
	Session string    `json:"session"`
	Sealed  []byte    `json:"sealed"`
	From    time.Time `json:"from"`
	Bound   int64     `json:"bound"`
	// Until is where the window this hold pays for ends: the next window,
	// a hand-over's, starts there.
	Until time.Time `json:"until"`
	// key is the hold's key while the lease is in this request's hands.
	key string
}

// creditsRefusal is a session KIFF held no credits for: why is KIFF's own
// code (no_plan, credits_used_up, limit_reached), or unavailable when KIFF
// didn't answer.
type creditsRefusal struct{ why string }

func (e *creditsRefusal) Error() string {
	return "KIFF held no credits for this browser session (" + e.why + ")"
}

type holdRunKey struct{}

// withHoldRun carries the kiff/agents run a call was made in (its permit's,
// as KIFF signed it) to the hold its session makes.
func withHoldRun(ctx context.Context, run string) context.Context {
	if run == "" {
		return ctx
	}
	return context.WithValue(ctx, holdRunKey{}, run)
}

func holdRunOf(ctx context.Context) string {
	r, _ := ctx.Value(holdRunKey{}).(string)
	return r
}

// holdUnavailable is the why of a hold KIFF didn't answer.
const holdUnavailable = "unavailable"

// holdBound is the seconds a hold pays for, from from to until: whole
// seconds rounded up, 1 at least, KIFF's most at most.
func holdBound(from, until time.Time) int64 {
	secs := int64((until.Sub(from) + time.Second - 1) / time.Second)
	return min(max(secs, 1), browserHoldMost)
}

// holdCredits holds l's session's credits at KIFF for its window from from
// until until (its count runs from from; KIFF's bound, from now to until),
// against tenant's own credits with its connector key. suffix names a hold
// after the lease's own (":hand"). It answers a *creditsRefusal when KIFF
// refuses or doesn't answer; then nothing is held.
func (s *Server) holdCredits(ctx context.Context, l *browserLease, tenant string, from, until time.Time, suffix string) error {
	ctx, cancel := context.WithTimeout(ctx, browserHoldWait)
	defer cancel()
	key, err := s.connectorKey(ctx, tenant)
	if err != nil {
		s.log().WarnContext(ctx, "browser hold: the connector key couldn't be opened", logerr.Err(err))
		return &creditsRefusal{why: holdUnavailable}
	}
	session := "bs_" + rand.Text()
	if len(l.Holds) > 0 {
		// KIFF holds a session once: a later window is its own session, the
		// first hand-over's ":hand", the next ":hand2", and so on.
		session = l.Holds[0].Session + suffix
		if n := len(l.Holds); n > 1 {
			session += strconv.Itoa(n)
		}
	}
	// KIFF counts a hold from when it's made, and sweeps one left open to its
	// whole bound once that end passes: the bound runs from now, so KIFF's
	// end is never before until, even for a window that starts later (a
	// hand-over's, from where the call's hold ends). From is what the count
	// runs from.
	made := s.now()
	bound := holdBound(made, until)
	// What it pays for ends at until, or sooner when KIFF's most cuts it.
	end := until
	if most := made.Add(time.Duration(bound) * time.Second); most.Before(end) {
		end = most
	}
	// The run the session's call was made in: the lease keeps it, so a
	// hand-over's later hold names the same run as the call's own.
	if l.AgentRun == "" {
		l.AgentRun = holdRunOf(ctx)
	}
	h, err := s.KIFF.HoldBrowser(ctx, key, session, bound, l.AgentRun)
	if cr := (*kiff.CreditsRefused)(nil); errors.As(err, &cr) {
		return &creditsRefusal{why: cr.Why}
	}
	if err != nil {
		s.log().WarnContext(ctx, "browser hold: KIFF didn't hold", slog.String("session", session), logerr.Err(err))
		return &creditsRefusal{why: holdUnavailable}
	}
	sealed, err := s.Sealer.Seal(ctx, []byte(h.Key), holdSealContext(tenant, h.ID))
	if err != nil {
		// Held but not kept: settle it now, at nothing, and start nothing.
		s.settleOne(context.WithoutCancel(ctx), leaseHold{ID: h.ID, key: h.Key}, tenant, 0)
		return &creditsRefusal{why: holdUnavailable}
	}
	l.Holds = append(l.Holds, leaseHold{ID: h.ID, Sealed: sealed, From: from.UTC(), Bound: h.BoundSeconds, key: h.Key, Session: session, Until: end.UTC()})
	if l.Tenant == "" {
		l.Tenant = tenant
	}
	return nil
}

func holdSealContext(tenant, id string) map[string]string {
	return map[string]string{"tenant": tenant, "kind": "browser-hold", "hold": id}
}

// settleHolds settles each of l's holds once, at the seconds its session ran
// in that hold's window: none when the worker never started it. Best effort:
// a settle that fails is KIFF's sweep's, at its bound.
func (s *Server) settleHolds(ctx context.Context, l *browserLease) {
	if len(l.Holds) == 0 {
		return
	}
	now := s.now()
	for _, h := range l.Holds {
		var secs int64
		if l.Started && now.After(h.From) {
			secs = min(int64((now.Sub(h.From)+time.Second-1)/time.Second), h.Bound)
		}
		s.settleOne(ctx, h, l.Tenant, secs)
	}
	l.Holds = nil
}

// settleOne settles one hold at secs, opening its key when this request
// doesn't hold it.
func (s *Server) settleOne(ctx context.Context, h leaseHold, tenant string, secs int64) {
	ctx, cancel := context.WithTimeout(ctx, browserHoldSettleWait)
	defer cancel()
	key := h.key
	if key == "" {
		k, err := s.Sealer.Open(ctx, h.Sealed, holdSealContext(tenant, h.ID))
		if err != nil {
			s.log().WarnContext(ctx, "browser hold: its key couldn't be opened; KIFF's sweep settles it", slog.String("hold", h.ID), logerr.Err(err))
			return
		}
		key = string(k)
	}
	if err := s.KIFF.SettleBrowserHold(ctx, kiff.BrowserHold{ID: h.ID, Key: key}, secs); err != nil {
		s.log().WarnContext(ctx, "browser hold: not settled; KIFF's sweep settles it", slog.String("hold", h.ID), logerr.Err(err))
	}
}

// holdHandWindow holds the credits for a hand-over that keeps l's session
// until until, past what its holds pay for: a second hold, from where they
// end. A refusal holds nothing more, and the hand-over isn't made.
func (s *Server) holdHandWindow(ctx context.Context, l *browserLease, until time.Time) error {
	if !s.BrowserHolds || len(l.Holds) == 0 {
		return nil
	}
	// The windows already held end where the last one does (its Until, not
	// From plus its bound: a hand-over's bound runs from when it was made).
	paid := l.Holds[len(l.Holds)-1].Until
	if !until.After(paid) {
		return nil
	}
	return s.holdCredits(ctx, l, l.Tenant, paid, until, ":hand")
}

// creditsRefusalResult is a call refused because KIFF held no credits for
// its session: nothing was sent, and the taf is told why, in KIFF's code.
func creditsRefusalResult(err *creditsRefusal) map[string]any {
	why := "this account's credits don't cover a browser session, so it didn't start"
	if err.why == holdUnavailable {
		why = "KIFF couldn't hold this account's credits for a browser session just now, so it didn't start"
	}
	r := browserRefusal(browser.CodeBrowserCredits, why, false)
	r["structuredContent"].(map[string]any)["why"] = err.why
	return r
}

// leaseRefusal is a call refused for its lease, with nothing sent: KIFF held
// no credits for its session, the account's browser is busy, or its
// sessions couldn't be read.
func leaseRefusal(ctx context.Context, err error, left time.Duration) map[string]any {
	if cr := (*creditsRefusal)(nil); errors.As(err, &cr) {
		return creditsRefusalResult(cr)
	}
	endingOf(ctx).busy = busyWhy(err)
	if w := (*lineWait)(nil); errors.As(err, &w) {
		return lineRefusal(w)
	}
	if errors.Is(err, errBrowserBusy) {
		return busyRefusal(left)
	}
	return browserRefusal(CodeRecordUnavailable, "planque could not read this account's browser sessions", false)
}
