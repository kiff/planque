package planque

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// shopEnv is a server with the warm browser on, whose account may run
// several sessions at once, and two connections at the same shop.
func shopEnv(t *testing.T) (*browserEnv, *Grant, *Grant) {
	t.Helper()
	e, one := sendEnv(t)
	e.s.BrowserWarm, e.s.BrowserSessions = true, 3
	other := e.connect()
	if other.ID == one.ID {
		t.Fatal("the two connections are one")
	}
	return e, one, other
}

// openIn is a call of g's run that opens the shop's page, by the name the
// tool has on g (a second connection's has its own): its code, when refused.
func (e *browserEnv) openIn(g *Grant, run string) string {
	e.t.Helper()
	i := slices.IndexFunc(g.Tools, func(t GrantedTool) bool { return t.Tool == browseOpen })
	_, sc := e.callAt(g, run, time.Now(), g.Tools[i].Name, map[string]any{"url": fakes.ShopItem})
	return code(sc)
}

// onShop leases the shop for another account's session, as a call at work
// does: it answers what frees it.
func (e *browserEnv) onShop() (free func()) {
	e.t.Helper()
	l, _, err := e.s.takeBrowserLease(context.Background(), "t_other", []string{"shop.example"}, time.Now().Add(5*time.Minute))
	if err != nil {
		e.t.Fatalf("the shop isn't free: %v", err)
	}
	return func() { e.s.dropBrowserLease(context.Background(), l) }
}

// Two connections at one shop both answer, turn after turn, while each
// one's run keeps its browser: a kept browser gives the shop back at its
// call's end. Each goes on in its own, never in the other's: a page is one
// taf's, also with one person behind both.
// Plant: the kept session's sites not given back (restSession out of
// keepRun) refuses the second connection.
func TestTwoConnectionsAtOneShopBothAnswer(t *testing.T) {
	e, one, other := shopEnv(t)
	if c := e.openIn(one, "run_a"); c != "" {
		t.Fatalf("the first connection: %s", c)
	}
	first := e.b.LastSession()
	if c := e.openIn(other, "run_b"); c != "" {
		t.Fatalf("the second connection, while the first's browser waits: %s", c)
	}
	second := e.b.LastSession()
	if first == second || e.b.Sessions != 2 || !e.sessionOpen(first) || !e.sessionOpen(second) {
		t.Fatalf("each connection's own browser, kept: %s and %s of %d", first, second, e.b.Sessions)
	}
	for _, c := range []struct {
		g   *Grant
		run string
	}{{one, "run_a"}, {other, "run_b"}} {
		if got := e.openIn(c.g, c.run); got != "" {
			t.Fatalf("%s's next call: %s", c.run, got)
		}
	}
	if e.b.Sessions != 2 {
		t.Fatalf("a run's next call didn't go on in its own browser: %d started", e.b.Sessions)
	}
	var a, b runKeep
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skRunKeep(one.ID), &a); err != nil || a.Session != first {
		t.Fatalf("the first connection keeps %q (%v), want %q", a.Session, err, first)
	}
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skRunKeep(other.ID), &b); err != nil || b.Session != second {
		t.Fatalf("the second connection keeps %q (%v), want %q", b.Session, err, second)
	}
}

// The pause between two pages of a site holds across two kept browsers: a
// session is started, and a kept one woken, with the time of the shop's
// last page, whoever opened it.
// Plants: keepPace out of restSession starts the second with none; the
// kept session woken with the pace it rested with gives it its own.
func TestThePauseBetweenPagesHoldsAcrossKeptBrowsers(t *testing.T) {
	e, one, other := shopEnv(t)
	shop := browser.PaceKey(fakes.ShopItem)
	before := time.Now().UnixMilli()
	if c := e.openIn(one, "run_a"); c != "" {
		t.Fatal(c)
	}
	mid := time.Now().UnixMilli()
	time.Sleep(5 * time.Millisecond)
	if c := e.openIn(other, "run_b"); c != "" {
		t.Fatal(c)
	}
	if got := e.b.Paces[len(e.b.Paces)-1][shop]; got < before || got > mid {
		t.Fatalf("the second browser started with the shop's last page at %d, want the first's, %d to %d", got, before, mid)
	}
	if c := e.openIn(one, "run_a"); c != "" {
		t.Fatal(c)
	}
	if len(e.b.Woken) != 1 || e.b.Woken[0][shop] <= mid {
		t.Fatalf("the first browser was woken with %v, want the shop's page after %d", e.b.Woken, mid)
	}
}

// A run's next call that finds another session on its site is refused as
// any call is, and its kept browser stays as it was for the call after.
// Plants: the kept session ended on a busy site starts a second one; the
// other session's whole lease told as the wait is past what a taf waits.
func TestAKeptBrowserOutlastsABusySite(t *testing.T) {
	e, g, _ := shopEnv(t)
	if c := e.openIn(g, "run_a"); c != "" {
		t.Fatal(c)
	}
	first := e.b.LastSession()
	free := e.onShop()
	_, sc := e.callAt(g, "run_a", time.Now(), browseOpen, map[string]any{"url": fakes.ShopItem})
	if wait, _ := sc["retry_after"].(float64); code(sc) != browser.CodeBrowserBusy || wait < lineRetryLeast.Seconds() || wait > lineRetryMost.Seconds() {
		t.Fatalf("a call on a site another session is on: %v", sc)
	}
	if len(e.b.Woken) != 0 || !e.sessionOpen(first) {
		t.Fatalf("the kept browser was touched: woken %v", e.b.Woken)
	}
	free()
	if c := e.openIn(g, "run_a"); c != "" || e.b.Sessions != 1 || len(e.b.Woken) != 1 {
		t.Fatalf("the call after: %q, %d started, woken %d", c, e.b.Sessions, len(e.b.Woken))
	}
}

// A kept browser's sign-ins are saved as it closes: the run signed in, the
// next run ends its browser, and starts from what it was signed in to.
// Plant: keepSessionState out of endRun starts it signed out.
func TestAKeptBrowsersSignInsAreSavedAsItCloses(t *testing.T) {
	e, g, _ := shopEnv(t)
	if out, sc := e.callAt(g, "run_a", time.Now(), browseAct, map[string]any{"url": fakes.ShopLogin, "read": e.b.ReadOf(fakes.ShopLogin),
		"steps": []map[string]any{{"fill": "user", "value": "ana@example.com", "label": "Email"}, {"click": "signin", "label": "Sign in", "submits": true}}}); code(sc) != "" {
		t.Fatalf("sign in: %s", out)
	}
	first := e.b.LastSession()
	if !e.sessionOpen(first) {
		t.Fatal("the run's browser wasn't kept")
	}
	if c := e.openIn(g, "run_b"); c != "" {
		t.Fatal(c)
	}
	if e.sessionOpen(first) || e.b.Sessions != 2 || !strings.Contains(string(e.b.States[1]), "signed-in") {
		t.Fatalf("the next run started with %q (the first still open: %v)", e.b.States, e.sessionOpen(first))
	}
}

// A send that waits for its person gives the shop back, and is served to no
// call meanwhile, the same taf's included: only the person's yes takes it.
// The shop is free again once it's sent.
// Plants: the rest out of handSend refuses the others; the one after the
// release leaves the shop shut.
func TestAHeldSendWaitsWithoutItsSite(t *testing.T) {
	e, g, other := shopEnv(t)
	hand := e.handed(g)
	held := e.b.LastSession()
	e.onShop()()
	if c := e.openIn(other, "run_b"); c != "" {
		t.Fatalf("another taf, while the send waits: %s", c)
	}
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); e.b.LastSession() == held {
		t.Fatalf("the same taf's call was given the held send's browser: %s %v", out, sc)
	}
	if len(e.b.Arrived) != 0 || len(e.b.Woken) != 0 || !e.sessionOpen(held) {
		t.Fatalf("the held send's browser was touched: arrived %q, woken %v", e.b.Arrived, e.b.Woken)
	}
	_, v := e.sendView(g, hand)
	if st, out := e.signedSend(g, hand, v["digest"].(string)); st != 200 || out["sent"] != true || len(e.b.Arrived) != 1 {
		t.Fatalf("Send it: %d %v, arrived %q", st, out, e.b.Arrived)
	}
	e.onShop()()
}

// The person says yes while another session is on the shop: their send
// waits its turn inside that yes. It goes as soon as the shop is free, once;
// and where the shop stays taken past the wait, nothing is sent, the hold
// stands as it was, and the same yes goes on asking.
// Plants: the site not taken again before the release sends over the other
// session; the hold ended on a busy site loses it.
func TestAHeldSendWaitsItsTurnInsideTheYes(t *testing.T) {
	t.Run("within the wait", func(t *testing.T) {
		shortLeaseWaits(t, 5*time.Second)
		e, g, _ := shopEnv(t)
		hand := e.handed(g)
		_, v := e.sendView(g, hand)
		free := e.onShop()
		early := make(chan int, 1)
		time.AfterFunc(100*time.Millisecond, func() { early <- len(e.b.Arrived); free() })
		if st, out := e.signedSend(g, hand, v["digest"].(string)); st != 200 || out["sent"] != true {
			t.Fatalf("Send it: %d %v", st, out)
		}
		if n := <-early; n != 0 || len(e.b.Arrived) != 1 {
			t.Fatalf("sent %d while the other session was on the shop, %d in all", n, len(e.b.Arrived))
		}
	})
	t.Run("past the wait", func(t *testing.T) {
		shortLeaseWaits(t, 30*time.Millisecond)
		e, g, _ := shopEnv(t)
		hand := e.handed(g)
		u, v := e.sendView(g, hand)
		digest := v["digest"].(string)
		free := e.onShop()
		for range 2 {
			st, out := e.signedSend(g, hand, digest)
			if words, _ := out["words"].(string); st != 409 || out["sent"] != false || out["code"] != codeSendWaits || out["retry_after"] != float64(sendWaitsRetry) || words == "" {
				t.Fatalf("Send it while the shop is taken: %d %v", st, out)
			}
			if got := e.result(g, hand); got["state"] != handWaiting || len(e.b.Arrived) != 0 {
				t.Fatalf("the hold after it: %v, arrived %q", got, e.b.Arrived)
			}
		}
		free()
		if st, _, raw := e.view("POST", u+"/send", map[string]any{"digest": digest}); st != 200 || !strings.Contains(string(raw), `"sent":true`) {
			t.Fatalf("the same yes once the shop is free: %d %s", st, raw)
		}
		if len(e.b.Arrived) != 1 {
			t.Fatalf("arrived %q", e.b.Arrived)
		}
		e.onShop()()
	})
}

// A payment keeps its site through its whole step, and its page is never
// kept: a run's browser is ended before it, and none is left after it, the
// answer lost or not.
// Plant: endRunOf out of the payment leaves the run's own.
func TestAPaymentKeepsItsSiteAndLeavesNoBrowser(t *testing.T) {
	for _, lost := range []bool{false, true} {
		e, g, _ := shopEnv(t)
		if c := e.openIn(g, "run_a"); c != "" {
			t.Fatal(c)
		}
		kept := e.b.LastSession()
		e.b.LoseAnswer = lost
		if _, sc := e.callAt(g, "run_a", time.Now(), "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" || !e.sessionOpen(kept) {
			t.Fatalf("read: %v", sc)
		}
		// Another session tries the shop as the payment is clicked, and as
		// its browser closes with the answer in, or lost.
		var clicked, closing error
		try := func() (err error) {
			_, _, err = e.s.takeSiteLeases(context.Background(), []string{"shop.example"}, time.Now().Add(time.Minute))
			return err
		}
		e.b.BeforeClick = func() {
			clicked = try()
			e.b.BeforeClose = func() { closing = try() }
		}
		out, _ := e.call(g, browsePay, map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
		if len(e.b.Orders) != 1 || strings.Contains(out, "isn't known") != lost {
			t.Fatalf("lost %v: the pay: %s, orders %v", lost, out, e.b.Orders)
		}
		if !errors.Is(clicked, errBrowserBusy) || !errors.Is(closing, errBrowserBusy) {
			t.Fatalf("lost %v: another session could take the shop while it paid: %v, %v", lost, clicked, closing)
		}
		if e.sessionOpen(kept) || e.sessionOpen(e.b.LastSession()) {
			t.Fatalf("lost %v: a browser is left after a payment", lost)
		}
	}
}

// A worker that can't rest a session yet goes on as today: a kept browser
// keeps its site, its run goes on in it, and a held send goes at its yes.
func TestAWorkerThatCantRestKeepsItsSite(t *testing.T) {
	e, g, other := shopEnv(t)
	e.b.Contract = browser.RestContract - 1
	if c := e.openIn(g, "run_a"); c != "" {
		t.Fatal(c)
	}
	if c := e.openIn(other, "run_b"); c != browser.CodeBrowserBusy {
		t.Fatalf("another connection while the kept browser has the shop: %q", c)
	}
	if c := e.openIn(g, "run_a"); c != "" || e.b.Sessions != 1 || len(e.b.Woken) != 0 {
		t.Fatalf("the run's next call: %q, %d started, woken %v", c, e.b.Sessions, e.b.Woken)
	}
	hand := e.handed(g)
	_, v := e.sendView(g, hand)
	if st, out := e.signedSend(g, hand, v["digest"].(string)); st != 200 || out["sent"] != true || len(e.b.Woken) != 0 {
		t.Fatalf("Send it: %d %v, woken %v", st, out, e.b.Woken)
	}
}

// Where an account may run a set number of sessions, one that only waits
// keeps no call out: it's ended first, its sign-ins sealed, and its run's
// next call starts from them. One at work is waited for, and so is a send
// that waits for its person.
// Plants: endIdleRun out of takeBrowserSlot refuses the other connection;
// a held send's session taken for an idle one ends it.
func TestAnIdleBrowserGivesWayAtTheAccountsCap(t *testing.T) {
	e, g, other := shopEnv(t)
	e.s.BrowserSessions = 1
	if out, sc := e.callAt(g, "run_a", time.Now(), browseAct, map[string]any{"url": fakes.ShopLogin, "read": e.b.ReadOf(fakes.ShopLogin),
		"steps": []map[string]any{{"fill": "user", "value": "ana@example.com", "label": "Email"}, {"click": "signin", "label": "Sign in", "submits": true}}}); code(sc) != "" {
		t.Fatalf("sign in: %s", out)
	}
	first := e.b.LastSession()
	if c := e.openIn(other, "run_b"); c != "" {
		t.Fatalf("the other connection, while the first's browser waits: %s", c)
	}
	if e.sessionOpen(first) || strings.Contains(string(e.b.States[1]), "signed-in") {
		t.Fatalf("the idle browser is still open (%v), or its sign-in went to another connection: %q", e.sessionOpen(first), e.b.States[1])
	}
	if c := e.openIn(g, "run_a"); c != "" || !strings.Contains(string(e.b.States[2]), "signed-in") {
		t.Fatalf("the first run's next call: %q, started from %q", c, e.b.States)
	}
	atWork, _, err := e.s.takeBrowserLease(context.Background(), tenant, []string{"other.example"}, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("a call at work: %v", err)
	}
	if c := e.openIn(other, "run_b"); c != browser.CodeBrowserBusy {
		t.Fatalf("a call while the account's one session is at work: %q", c)
	}
	e.s.dropBrowserLease(context.Background(), atWork)
	hand := e.handed(g)
	held := e.b.LastSession()
	if c := e.openIn(other, "run_b"); c != browser.CodeBrowserBusy || !e.sessionOpen(held) || e.result(g, hand)["state"] != handWaiting {
		t.Fatalf("a call while a send waits for its person: %q, its browser open %v", c, e.sessionOpen(held))
	}
}

// Each wait says its own reason in planque's log, beside browser_busy, and
// the answer never does: who else is on a site is nobody's to hear.
// Plant: any one reason given another's word fails its row.
func TestABusyBrowserSaysWhyInTheLogAlone(t *testing.T) {
	for _, c := range []struct {
		why  string
		make func(e *browserEnv)
	}{
		{busySite, func(e *browserEnv) { e.onShop() }},
		{busySpacing, func(e *browserEnv) {
			l, _, err := e.s.takeBrowserLease(context.Background(), "t_other", []string{"shop.example"}, time.Now().Add(5*time.Minute))
			if err != nil {
				e.t.Fatal(err)
			}
			e.s.freeSiteLeases(context.Background(), l.Sites, true)
		}},
		{busyAccount, func(e *browserEnv) {
			e.s.BrowserSessions = 1
			if _, _, err := e.s.takeBrowserLease(context.Background(), tenant, []string{"other.example"}, time.Now().Add(time.Minute)); err != nil {
				e.t.Fatal(err)
			}
		}},
		{busyTask, func(e *browserEnv) { e.b.Busy = true }},
	} {
		t.Run(c.why, func(t *testing.T) {
			e, g, _ := shopEnv(t)
			c.make(e)
			ctx, end := withEnding(context.Background())
			raw := mustJSON(map[string]any{"url": fakes.ShopItem, IdempotencyArg: "op_why"})
			res := e.s.call(ctx, g, browseOpen, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browseOpen, Sub: g.Request.Agent, Op: "op_why", Args: raw}))
			var logs strings.Builder
			e.s.Logger = slog.New(slog.NewTextHandler(&logs, nil))
			e.s.noteCall(ctx, g, end, res, time.Second)
			if line := logs.String(); !strings.Contains(line, "code=browser_busy busy="+c.why) {
				t.Fatalf("the call's line: %s", line)
			}
			if raw, _ := json.Marshal(res); strings.Contains(string(raw), c.why) || strings.Contains(string(raw), "account") {
				t.Fatalf("the answer says whose or why: %s", raw)
			}
		})
	}
}

// gone ends the last session at its worker, as a kept one that lapsed or
// whose task died: planque isn't told.
func (e *browserEnv) gone() {
	e.t.Helper()
	sess, err := e.b.Resume(context.Background(), e.b.LastSession())
	if err != nil {
		e.t.Fatal(err)
	}
	_, _ = sess.Close(context.Background())
}

// added is how many times the shop's Add to cart was pressed.
func (e *browserEnv) added() (n int) {
	for _, st := range e.b.Steps {
		if st.Step.Click == "add" {
			n++
		}
	}
	return n
}

// A person's yes that comes after the run's browser has gone: the step is
// sent once, on the page opened again, with what the run had there, and at
// once, since a browser that rested had no shop to give back.
// Plants: the state not sealed as it rests starts the next one signed out;
// sites not given back as it rests start the shop's longest spacing as the
// gone browser is let go, and the step is refused.
func TestALateYesGoesOnWhereTheRunWas(t *testing.T) {
	e, g, _ := shopEnv(t)
	e.b.Holds = nil // its Add to cart sends nothing that is held
	asked := time.Now()
	if out, sc := e.callAt(g, "run_a", asked, browseAct, map[string]any{"url": fakes.ShopLogin, "read": e.b.ReadOf(fakes.ShopLogin),
		"steps": []map[string]any{{"fill": "user", "value": "ana@example.com", "label": "Email"}, {"click": "signin", "label": "Sign in", "submits": true}}}); code(sc) != "" {
		t.Fatalf("sign in: %s", out)
	}
	e.gone()
	// The clock goes on from there: a call that waits sees its wait end.
	at := asked.Add(browserRunKeep + 2*time.Minute)
	began := time.Now()
	defer e.clock(func() time.Time { return at.Add(time.Since(began)) })()
	out, sc := e.callOn(g, "run_a", "exc_late", at, browseAct, e.addToCart())
	if code(sc) != "" || e.added() != 1 {
		t.Fatalf("a yes after the browser had gone: %s (pressed %d times)", out, e.added())
	}
	if e.b.Sessions != 2 || !strings.Contains(string(e.b.States[1]), "signed-in") {
		t.Fatalf("the browser that went on (%d started) began from %s", e.b.Sessions, e.b.States[len(e.b.States)-1])
	}
}

// The same yes while another session is on the shop waits its turn inside
// it, and the step is sent once. When its turn doesn't come, or the page
// isn't the one they read any more, it's refused with why, and nothing is
// pressed.
// Plant: an approved call that doesn't wait (waitEnd answering now) is
// refused in the first.
func TestALateYesWaitsItsTurnOrSaysWhy(t *testing.T) {
	late := func(t *testing.T, wait time.Duration, args func(e *browserEnv) map[string]any, on func(e *browserEnv)) (*browserEnv, map[string]any) {
		shortLeaseWaits(t, wait)
		e, g, _ := shopEnv(t)
		e.b.Holds = nil // its Add to cart sends nothing that is held
		if c := e.openIn(g, "run_a"); c != "" {
			t.Fatal(c)
		}
		e.gone()
		on(e)
		_, sc := e.callOn(g, "run_a", "exc_late", time.Now(), browseAct, args(e))
		return e, sc
	}
	t.Run("its turn comes", func(t *testing.T) {
		e, sc := late(t, 5*time.Second, (*browserEnv).addToCart, func(e *browserEnv) {
			free := e.onShop()
			go func() { time.Sleep(200 * time.Millisecond); free() }()
		})
		if code(sc) != "" || e.added() != 1 {
			t.Fatalf("%v (pressed %d times)", sc, e.added())
		}
	})
	t.Run("its turn doesn't", func(t *testing.T) {
		e, sc := late(t, 200*time.Millisecond, (*browserEnv).addToCart, func(e *browserEnv) { e.onShop() })
		if code(sc) != browser.CodeBrowserBusy || sc["sent"] != false || sc["retry_after"] == nil || e.b.Sessions != 1 || e.added() != 0 {
			t.Fatalf("%v (%d started, pressed %d times)", sc, e.b.Sessions, e.added())
		}
	})
	t.Run("the page moved", func(t *testing.T) {
		e, sc := late(t, 5*time.Second, func(e *browserEnv) map[string]any {
			a := e.addToCart()
			a["read"] = "rd_as_it_was"
			return a
		}, func(*browserEnv) {})
		if code(sc) != browser.CodePageChanged || sc["sent"] != false || e.added() != 0 {
			t.Fatalf("%v (pressed %d times)", sc, e.added())
		}
	})
}
