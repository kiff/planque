package planque

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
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
	defer e.clock(func() time.Time { return at })()
	return e.callOn(g, run, "", at, tool, args)
}

// clock sets planque's clock, until back.
func (e *browserEnv) clock(now func() time.Time) (back func()) {
	e.s.Now, e.s.Permits.Now = now, now
	return func() { e.s.Now, e.s.Permits.Now = nil, nil }
}

// callOn makes one call on a permit of at that names the person's approval,
// if any.
func (e *browserEnv) callOn(g *Grant, run, approval string, at time.Time, tool string, args map[string]any) (string, map[string]any) {
	e.t.Helper()
	op := "op_" + strings.ToLower(tool) + "_" + randomSuffix()
	args[IdempotencyArg] = op
	raw := mustJSON(args)
	return textOf(e.s.call(context.Background(), g, tool, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: tool,
		Sub: g.Request.Agent, Op: op, Args: raw, Run: run, Approval: approval, IssuedAt: at})))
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
// starts a second session for the act; poolKeep out of keepRun lets the
// pool record lapse with the call's lease.
func TestARunsCallsShareOneBrowserSession(t *testing.T) {
	e, g := newHandEnv(t)
	e.s.BrowserSetter = &fakeSetter{}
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
	// Its pool record outlives the call's own lease (5 minutes with no
	// deadline): the count can't fall under the session while it waits.
	if n, _ := browserpool.Running(context.Background(), e.s.KV, opened.Add(5*time.Minute+30*time.Second)); n != 1 {
		t.Fatalf("the run's pool record during the wait: %d running", n)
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

// A product's page read with no browser, after the same run opened the shop: the run's kept session gave the shop back, so the
// read isn't told that its own browser is busy with another call, and the run's next page goes on in it. With a worker that
// rests no session yet, the kept one holds the shop: it ends first, and the next page starts from the sign-ins it ended with.
func TestAProductReadIsntKeptOutByItsOwnRun(t *testing.T) {
	for _, browsers := range []int{1, 2} {
		for _, rests := range []bool{true, false} {
			t.Run(fmt.Sprintf("%d browsers, rests %v", browsers, rests), func(t *testing.T) { productReadInARun(t, browsers, rests) })
		}
	}
}

// Invariant: an account's plain reads go one at a time, and one that waits for another ends no browser of the account's
func TestAPlainReadIsCountedApart(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Product, e.s.BrowserWarm = true, true
	g, st, out := e.connectTools(browseOpen, productData)
	if st != 200 {
		t.Fatalf("connect: %d %v", st, out)
	}
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Title: "TV", Text: "the page's words", Product: productRead()}}
	at := time.Now()
	if out, sc := e.callAt(g, "run_a", at, browseOpen, map[string]any{"url": productPage}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	opened := e.b.LastSession()
	other, _, err := e.s.takeBrowserLease(withPlainRead(context.Background()), tenant, []string{"other.example"}, at.Add(time.Minute))
	if err != nil {
		t.Fatalf("a plain read beside the account's one browser: %v", err)
	}
	if _, sc := e.callAt(g, "run_a", at.Add(5*time.Second), productData, map[string]any{"url": productPage}); code(sc) != browser.CodeBrowserBusy {
		t.Errorf("a second plain read at once: %v", sc)
	}
	if !e.sessionOpen(opened) {
		t.Error("a plain read that had to wait ended the run's browser")
	}
	e.s.dropBrowserLease(context.Background(), other)
	if out, sc := e.callAt(g, "run_a", at.Add(10*time.Second), productData, map[string]any{"url": productPage}); code(sc) != "" {
		t.Errorf("once the other had ended: %s", out)
	}
	if !e.sessionOpen(opened) {
		t.Error("the plain read ended the run's browser")
	}
}

// Invariant: a browser kept before its worker could rest one doesn't keep its own run's product read out once the worker can
func TestAProductReadIsntKeptOutByABrowserKeptBeforeTheRoll(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Product, e.s.BrowserWarm, e.s.BrowserSessions = true, true, 2
	e.b.Contract = browser.RestContract - 1
	g, st, out := e.connectTools(browseOpen, productData)
	if st != 200 {
		t.Fatalf("connect: %d %v", st, out)
	}
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Title: "TV", Text: "the page's words", Product: productRead()}}
	at := time.Now()
	if out, sc := e.callAt(g, "run_a", at, browseOpen, map[string]any{"url": productPage}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	opened := e.b.LastSession()
	if !e.sessionOpen(opened) {
		t.Fatal("the open's session wasn't kept, so this proves nothing")
	}
	e.b.Contract = browser.RestContract
	e.s.worker = workerCheck{} // asked again
	if !e.s.rests(context.Background()) {
		t.Fatal("the worker doesn't rest a session now, so this proves nothing")
	}
	if out, sc := e.callAt(g, "run_a", at.Add(5*time.Second), productData, map[string]any{"url": productPage}); code(sc) != "" || sc["way"] != wayPlainGet {
		t.Fatalf("the same run's product read: %s", out)
	}
	if e.sessionOpen(opened) {
		t.Error("the browser that held the shop is still open")
	}
}

func productReadInARun(t *testing.T, browsers int, rests bool) {
	e := newBrowserEnv(t)
	e.s.Product, e.s.BrowserWarm, e.s.BrowserSessions = true, true, browsers
	if !rests {
		e.b.Contract = browser.RestContract - 1
	}
	g, st, out := e.connectTools(browseOpen, productData)
	if st != 200 {
		t.Fatalf("connect: %d %v", st, out)
	}
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Title: "TV", Text: "the page's words", Product: productRead()}}
	at := time.Now()
	if out, sc := e.callAt(g, "run_a", at, browseOpen, map[string]any{"url": productPage}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	opened := e.b.LastSession()
	if !e.sessionOpen(opened) {
		t.Fatal("the open's session wasn't kept, so this proves nothing")
	}
	if out, sc := e.callAt(g, "run_a", at.Add(5*time.Second), productData, map[string]any{"url": productPage}); code(sc) != "" || sc["way"] != wayPlainGet {
		t.Fatalf("the same run's product read: %s", out)
	}
	if e.sessionOpen(opened) != rests {
		t.Errorf("the open's session after it: open %v", !rests)
	}
	if out, sc := e.callAt(g, "run_a", at.Add(10*time.Second), browseOpen, map[string]any{"url": productPage}); code(sc) != "" {
		t.Fatalf("the run's next page: %s", out)
	}
	if out, sc := e.callAt(g, "run_b", at.Add(15*time.Second), productData, map[string]any{"url": productPage}); code(sc) != "" {
		t.Fatalf("another run of the same taf: %s", out)
	}
	// A session that isn't its own run's isn't its to end: it's waited for.
	now := at.Add(20 * time.Second)
	e.s.Now = func() time.Time { return now }
	theirs, _, err := e.s.takeBrowserLease(context.Background(), tenant, []string{"shop.example"}, now.Add(time.Minute))
	e.s.Now = nil
	if err != nil {
		t.Fatalf("another taf's session: %v", err)
	}
	if _, sc := e.callAt(g, "run_b", now.Add(5*time.Second), productData, map[string]any{"url": productPage}); code(sc) != browser.CodeBrowserBusy {
		t.Errorf("a product read ran over another taf's browser: %v", sc)
	}
	e.s.dropBrowserLease(context.Background(), theirs)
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

// A kept session's idle time is never charged: each call's seconds settle at
// its end, from its lease, and the run's next call holds its own. The
// person's 5-minute approval wait between two calls, and the keep after the
// last one, settle at nothing, and no hold is open while the session waits.
// The calls here take no time on the test's clock, so every second charged
// would be idle time.
// Plant: the call's hold left open over the keep (settleHolds out of keepRun,
// the window held as a hand-over's) charges the wait.
func TestAKeptRunsWaitIsNeverCharged(t *testing.T) {
	e := holdsEnv(t, 100)
	e.s.HostedHand = true
	g := e.connect()
	at := time.Now()
	open := func() []fakes.BrowserHold {
		var o []fakes.BrowserHold
		for _, h := range e.kiff.BrowserHoldsMade() {
			if !h.Settled {
				o = append(o, h)
			}
		}
		return o
	}
	if out, sc := e.callAt(g, "run_a", at, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	if o := open(); len(o) != 0 {
		t.Fatalf("holds open over the wait: %+v", o)
	}
	if out, sc := e.callAt(g, "run_a", at.Add(5*time.Minute), browseAct, e.addToCart()); code(sc) != "" {
		t.Fatalf("the act after the wait: %s", out)
	}
	if e.b.Sessions != 1 {
		t.Fatalf("the act started its own session: %d", e.b.Sessions)
	}
	if n := len(e.kiff.BrowserHoldsMade()); n != 2 {
		t.Fatalf("holds made for two calls: %d", n)
	}
	if o := open(); len(o) != 0 {
		t.Fatalf("holds open over the keep after the last call: %+v", o)
	}
	// Another run ends run a's session past its whole keep.
	if out, sc := e.callAt(g, "run_b", at.Add(5*time.Minute+browserRunKeep), browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("run b's open: %s", out)
	}
	for _, h := range e.kiff.BrowserHoldsMade()[:2] {
		if !h.Settled || h.Settles != 1 || h.Seconds != 0 || h.Asked != 0 {
			t.Fatalf("run a was charged for waiting: %+v", h)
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

// A site the owner takes off mid-run stops at once: the run's next call
// doesn't resume the session the worker fenced with the old list, which is
// ended, and a new one starts with the list as it is now.
// Plant: the fence comparison out of resumeRun resumes the session started
// with both sites.
func TestASiteTakenOffMidRunEndsTheKeptSession(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connectSites("shop.example", "other.example")
	at := time.Now()
	if out, sc := e.callAt(g, "run_a", at, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	first := e.b.LastSession()
	st, offer := e.askSitesOn(g, "shop.example")
	if st != 200 {
		t.Fatalf("ask: %d %v", st, offer)
	}
	if st, out := e.approveSitesOn(g, offer["digest"].(string)); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	g = e.reload(g)
	if out, sc := e.callAt(g, "run_a", at.Add(time.Minute), browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the run's next open: %s", out)
	}
	if e.b.Sessions != 2 || e.b.LastSession() == first || e.sessionOpen(first) {
		t.Fatalf("the run's next call resumed the old fence: %d started, the first still open %v", e.b.Sessions, e.sessionOpen(first))
	}
}
