package planque

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browserpool"
	"github.com/kiff/planque/internal/fakes"
)

// One browser session per run (browser_run.go). Each test names its plant:
// the guard whose removal makes it fail.

// callAt is the taf's call in run at at, on KIFF's permit made then: a
// run's calls minutes apart, each on its own permit. An empty run is a
// call made in none.
func (e *browserEnv) callAt(g *Grant, run string, at time.Time, tool string, args map[string]any) (string, map[string]any) {
	e.t.Helper()
	op := "op_" + strings.ToLower(tool) + "_" + randomSuffix()
	args[IdempotencyArg] = op
	raw := mustJSON(args)
	e.s.Now = func() time.Time { return at }
	e.s.Permits.Now = e.s.Now
	defer func() { e.s.Now, e.s.Permits.Now = nil, nil }()
	return textOf(e.s.call(context.Background(), g, tool, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: tool,
		Sub: g.Request.Agent, Op: op, Args: raw, Run: run, IssuedAt: at})))
}

func (e *browserEnv) addToCart() map[string]any {
	return map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": []map[string]any{{"click": "add", "label": "Add to cart", "submits": true}}}
}

// sessionOpen is whether the fake worker still holds session id.
func (e *browserEnv) sessionOpen(id string) bool {
	_, err := e.b.Resume(context.Background(), id)
	return err == nil
}

// A run's open, then the person's approval of its act several minutes
// later, then the act: both on one session, the one the open started,
// kept at the worker past the wait. The act never meets a fresh worker.
// Plant: endSession at every call's end, as before (keepRun never called),
// starts a second session for the act.
func TestARunsCallsShareOneBrowserSession(t *testing.T) {
	e, g := newHandEnv(t)
	opened := time.Now()
	if out, sc := e.callAt(g, "run_a", opened, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	first := e.b.LastSession()
	if e.b.Sessions != 1 || !e.sessionOpen(first) {
		t.Fatalf("the open's session wasn't kept for its run: %d started, open %v", e.b.Sessions, e.sessionOpen(first))
	}
	if kept := e.b.Kept[first]; kept.Before(opened.Add(browserRunKeep)) {
		t.Fatalf("the worker was asked to keep the session until %v, want %v", kept, opened.Add(browserRunKeep))
	}
	out, sc := e.callAt(g, "run_a", opened.Add(4*time.Minute), browseAct, e.addToCart())
	if code(sc) != "" {
		t.Fatalf("the act after the wait: %s", out)
	}
	if e.b.Sessions != 1 || e.b.LastSession() != first {
		t.Fatalf("the act started its own session: %d started, last %s, the run's %s", e.b.Sessions, e.b.LastSession(), first)
	}
	if n := len(e.b.Steps); n != 1 {
		t.Fatalf("steps run: %d", n)
	}
	// The act's states: the run's session started once, from the grant's
	// sign-ins, and never again.
	if len(e.b.States) != 1 {
		t.Fatalf("sessions started: %d", len(e.b.States))
	}
}

// A run's kept session ends when a call of the grant's in another run, or
// in none, comes: closed, its sign-ins sealed, its lease freed; that call's
// own session starts afresh. A call in no run isn't kept.
// Plant: endRun skipped (a call that doesn't resume never ends the kept
// session) leaves the first session open.
func TestAnotherRunEndsTheKeptSession(t *testing.T) {
	e, g := newHandEnv(t)
	at := time.Now()
	if out, sc := e.callAt(g, "run_a", at, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("run a's open: %s", out)
	}
	first := e.b.LastSession()
	if out, sc := e.callAt(g, "run_b", at.Add(time.Minute), browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("run b's open: %s", out)
	}
	second := e.b.LastSession()
	if e.b.Sessions != 2 || second == first || e.sessionOpen(first) {
		t.Fatalf("run b's open: %d started, run a's still open %v", e.b.Sessions, e.sessionOpen(first))
	}
	if !e.sessionOpen(second) {
		t.Fatal("run b's session wasn't kept for its run")
	}
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("a call in no run: %s", out)
	}
	third := e.b.LastSession()
	if e.b.Sessions != 3 || e.sessionOpen(second) || e.sessionOpen(third) {
		t.Fatalf("a call in no run: %d started, run b's open %v, its own open %v", e.b.Sessions, e.sessionOpen(second), e.sessionOpen(third))
	}
	if _, found, _ := e.s.KV.Get(context.Background(), tenantPK(tenant), skRunKeep(g.ID)); found {
		t.Fatal("a run's record outlived its session")
	}
}

// A run that called nothing for longer than browserRunKeep has let its
// session go: its next call starts afresh, as any call did before.
// Plant: the record's Until not checked resumes a session the worker has
// let go.
func TestALapsedRunStartsAfresh(t *testing.T) {
	e, g := newHandEnv(t)
	at := time.Now()
	if out, sc := e.callAt(g, "run_a", at, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	if out, sc := e.callAt(g, "run_a", at.Add(browserRunKeep+time.Minute), browseAct, e.addToCart()); code(sc) != "" {
		t.Fatalf("the act past the keep: %s", out)
	}
	if e.b.Sessions != 2 {
		t.Fatalf("the act past the keep resumed the lapsed session: %d started", e.b.Sessions)
	}
}

// A kept session the worker no longer has (its task ended) is let go, and
// the call starts afresh with nothing sent twice.
// Plant: a failed resume answered as the call's error, in place of a fresh
// start.
func TestARunsLostSessionStartsAfresh(t *testing.T) {
	e, g := newHandEnv(t)
	at := time.Now()
	if out, sc := e.callAt(g, "run_a", at, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	first := e.b.LastSession()
	s, _ := e.b.Resume(context.Background(), first)
	_, _ = s.Close(context.Background())
	if out, sc := e.callAt(g, "run_a", at.Add(time.Minute), browseAct, e.addToCart()); code(sc) != "" {
		t.Fatalf("the act after the worker lost the session: %s", out)
	}
	if e.b.Sessions != 2 || len(e.b.Steps) != 1 {
		t.Fatalf("after a lost session: %d started, %d steps", e.b.Sessions, len(e.b.Steps))
	}
}

// With credits held, a kept run pays for its keep as a hand-over does: a
// second hold for the window past the call's, and every hold settled once,
// at the seconds the session ran, when the run's session ends.
// Plant: holdBrowserLease left out of keepRun keeps the session past what
// KIFF held.
func TestAKeptRunHoldsItsWindowAndSettlesOnce(t *testing.T) {
	e := holdsEnv(t, 100)
	e.s.HostedHand = true
	g := e.connect()
	at := time.Now()
	if out, sc := e.callAt(g, "run_a", at, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	holds := e.kiff.BrowserHoldsMade()
	if len(holds) < 2 {
		t.Fatalf("the keep took no hold of its own: %+v", holds)
	}
	for _, h := range holds {
		if h.Settled {
			t.Fatalf("a kept run's hold settled while it's kept: %+v", h)
		}
	}
	if out, sc := e.callAt(g, "run_b", at.Add(time.Minute), browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("run b's open: %s", out)
	}
	for _, h := range e.kiff.BrowserHoldsMade()[:len(holds)] {
		if !h.Settled || h.Settles != 1 || h.Asked > h.Bound {
			t.Fatalf("run a's hold after its end: %+v", h)
		}
	}
}

// Between a run's calls its record stays in the pool, protected, until its
// keep ends: the count can't fall under the task that holds it, and the
// setter is asked to protect that task for the keep, not the call.
// Plant: poolKeep left out (the record lapses with the call's lease) lets
// the count fall once poolLowerEvery has passed.
func TestAKeptRunHoldsThePoolBetweenCalls(t *testing.T) {
	ctx := context.Background()
	set := &fakeSetter{}
	s, now := poolServer(set)
	l, _, err := s.takeBrowserLease(ctx, "t_a", nil, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	s.poolStarted(ctx, l, atTask{addr: "10.0.1.5:8787"})
	until := now.Add(browserRunKeep)
	s.poolKeep(ctx, l, until)
	if got := set.protects(); len(got) != 2 || got[1] != l.Run {
		t.Fatalf("protects asked: %v", got)
	}
	_, end, err := browserpool.Live(ctx, s.KV, l.Run, *now)
	if err != nil || !end.Equal(until) {
		t.Fatalf("the run's record: until %v, %v; want %v", end, err, until)
	}
	// Past the call's own lease and poolLowerEvery, another session's end
	// asks again: the kept run still counts.
	*now = now.Add(2 * time.Minute)
	b, _, err := s.takeBrowserLease(ctx, "t_b", nil, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, b)
	*now = now.Add(poolLowerEvery + time.Second)
	s.askPool(ctx)
	if got := set.counts(); got[len(got)-1] < browserpool.Desired(1, 0) {
		t.Fatalf("the count fell under the kept run: %v", got)
	}
	if n, _ := browserpool.Running(ctx, s.KV, *now); n != 1 {
		t.Fatalf("running: %d, want the kept run", n)
	}
}
