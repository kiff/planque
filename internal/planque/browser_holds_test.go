package planque

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/seal"
)

// holdsEnv is the browser env with KIFF's browser holds on and the account's
// credits at credits.
func holdsEnv(t *testing.T, credits int64) *browserEnv {
	t.Helper()
	e := newBrowserEnv(t)
	e.s.BrowserHolds = true
	e.kiff.BrowserCredits = map[string]int64{tenant: credits}
	// A session pays for the time between its start and its close. A test's is over within one tick of a coarse clock
	// (Windows' is 15 ms), and would pay for nothing: here each reading is later than the one before.
	var reads atomic.Int64
	e.s.Now = func() time.Time { return time.Now().Add(time.Duration(reads.Add(1)) * time.Millisecond) }
	return e
}

// A hosted session holds its whole bound against the account's credits
// before it starts, with the account's own connector key, and settles once
// at its close with the seconds from its lease to its close (docs/
// browser-scale-out.md §8; KIFF's docs/browser-holds.md).
func TestAHostedSessionHoldsItsCreditsAndSettlesOnce(t *testing.T) {
	e := holdsEnv(t, 100)
	g := e.connect()
	started := e.b.Sessions
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("an open with credits: %s %v", out, sc)
	}
	if e.b.Sessions != started+1 {
		t.Fatalf("the session didn't start: %d", e.b.Sessions)
	}
	holds := e.kiff.BrowserHoldsMade()
	if len(holds) != 1 {
		t.Fatalf("holds: %+v", holds)
	}
	h := holds[0]
	if h.Tenant != tenant || h.Bound < 1 || h.Bound > 600 || !strings.HasPrefix(h.Session, "bs_") {
		t.Fatalf("the hold: %+v", h)
	}
	if !h.Settled || h.Settles != 1 || h.Seconds > h.Bound || h.Seconds > 60 {
		t.Fatalf("the close didn't settle the hold once, at its seconds: %+v", h)
	}

	// The sign-in view holds its own ten minutes; it settles when it ends.
	if st, view := e.startView(g.ID, map[string]any{"url": fakes.ShopItem}); st != 200 {
		t.Fatalf("the view with credits: %d %v", st, view)
	}
	holds = e.kiff.BrowserHoldsMade()
	if len(holds) != 2 || holds[1].Bound != int64(signInViewTTL/time.Second) || holds[1].Session == h.Session || holds[1].Settled {
		t.Fatalf("the view's hold: %+v", holds)
	}
}

// A hold KIFF refuses for credits is a session that never starts: nothing is
// sent, the account's browser is freed at once (the next call with credits
// isn't told the browser is busy), and the refusal says why in KIFF's codes,
// never "busy". The phone's sign-in view says the same, in its words.
func TestARefusedHoldSendsNothingAndFreesTheBrowser(t *testing.T) {
	e := holdsEnv(t, 0)
	g := e.connect()
	started := e.b.Sessions
	out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != browser.CodeBrowserCredits || sc["sent"] != false || sc["why"] != "credits_used_up" || sc["retry_after"] != nil {
		t.Fatalf("an open with no credits left: %s %v", out, sc)
	}
	if !strings.Contains(out, "Nothing was sent") || strings.Contains(out, "busy") {
		t.Fatalf("the refusal's words: %s", out)
	}
	if e.b.Sessions != started {
		t.Fatalf("a refused hold started a session: %d", e.b.Sessions)
	}
	st, view := e.startView(g.ID, map[string]any{"url": fakes.ShopItem})
	if st != 402 || view["code"] != browser.CodeBrowserCredits || view["why"] != "credits_used_up" || view["words"] == "" || view["words"] == nil {
		t.Fatalf("the view with no credits left: %d %v", st, view)
	}
	if strings.Contains(view["words"].(string), "seconds") {
		t.Fatalf("the view's words read as a wait: %v", view["words"])
	}

	// No plan at all: the same, with KIFF's own reason.
	delete(e.kiff.BrowserCredits, tenant)
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserCredits || sc["why"] != "no_plan" {
		t.Fatalf("an open with no plan: %s %v", out, sc)
	}

	// Credits again: the browser was given back each time, so it starts.
	e.kiff.BrowserCredits[tenant] = 100
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("an open once the account has credits: %s %v", out, sc)
	}
	if e.b.Sessions != started+1 {
		t.Fatalf("sessions: %d, want %d", e.b.Sessions, started+1)
	}
}

// A hold KIFF doesn't answer is no hold: the session is refused the same
// way, nothing sent, and never taken as credit.
func TestAHoldKIFFDoesntAnswerIsNoCredit(t *testing.T) {
	e := holdsEnv(t, 100)
	g := e.connect()
	e.kiff.BrowserHoldsDown = true
	started := e.b.Sessions
	out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != browser.CodeBrowserCredits || sc["sent"] != false || sc["why"] != "unavailable" || e.b.Sessions != started {
		t.Fatalf("an open while KIFF can't hold: %s %v (sessions %d)", out, sc, e.b.Sessions)
	}
	// Said as KIFF not answering, never as the account out of credits.
	if !strings.Contains(out, "KIFF couldn't hold this account's credits") || strings.Contains(out, "don't cover") {
		t.Fatalf("the words while KIFF can't hold: %s", out)
	}
	e.kiff.BrowserHoldsDown = false
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("an open once KIFF answers: %s %v", out, sc)
	}
}

// A session whose worker never starts ran for nothing: its hold settles at
// 0 seconds, so the account pays nothing for a busy worker.
func TestAHoldWhoseSessionNeverStartedSettlesAtNothing(t *testing.T) {
	e := holdsEnv(t, 100)
	g := e.connect()
	e.b.Busy = true
	if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserBusy {
		t.Fatalf("a busy worker: %v", sc)
	}
	holds := e.kiff.BrowserHoldsMade()
	if len(holds) != 1 || !holds[0].Settled || holds[0].Seconds != 0 || holds[0].Settles != 1 {
		t.Fatalf("the hold of a session that never started: %+v", holds)
	}
}

// Off by default: until KIFF serves the holds, planque asks for none, and a
// session starts as before whatever the credits.
func TestBrowserHoldsAreOffUntilSwitchedOn(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("an open with the holds off: %s %v", out, sc)
	}
	if holds := e.kiff.BrowserHoldsMade(); len(holds) != 0 {
		t.Fatalf("holds asked with the switch off: %+v", holds)
	}
}

// A sign-in's health check is planque's own cost: it takes no hold, and an
// account with no credits still hears that its sign-in is about to stop.
func TestASignInHealthCheckHoldsNoCredits(t *testing.T) {
	e, g := healthEnv(t)
	e.s.BrowserHolds = true
	e.kiff.BrowserCredits = map[string]int64{}
	e.signIn(g, time.Now().Add(20*24*time.Hour))
	if st, out := e.health(g, "POST"); st != 200 || len(e.b.Checks) != 1 {
		t.Fatalf("a health check with no credits: %d %v", st, out)
	}
	if holds := e.kiff.BrowserHoldsMade(); len(holds) != 0 {
		t.Fatalf("a health check held credits: %+v", holds)
	}
}

// A held send handed to the person keeps the call's session past its lease:
// the added window is a second hold, from where the call's ends, and both
// settle once when the session ends, from the view's kept record (the key
// sealed there, opened at the close). A hand-over KIFF won't hold isn't
// made: the send stays held, and nothing is sent.
func TestAHandOversWindowIsASecondHold(t *testing.T) {
	e, g := sendEnv(t)
	e.s.BrowserHolds = true
	e.kiff.BrowserCredits = map[string]int64{tenant: 100}
	asked := time.Now()
	hand := e.handed(g)
	holds := e.kiff.BrowserHoldsMade()
	if len(holds) != 2 || holds[1].Session != holds[0].Session+":hand" || holds[0].Settled || holds[1].Settled {
		t.Fatalf("the hand-over's holds: %+v", holds)
	}
	// KIFF counts a hold from when it's made and sweeps it to its bound at
	// that end: the hand-over's hold must end no sooner than the hand-over
	// does, though its count starts where the call's hold ends.
	if end := holds[1].Made.Add(time.Duration(holds[1].Bound) * time.Second); end.Before(asked.Add(browser.HoldWindow - time.Second)) {
		t.Fatalf("the hand-over's hold ends at KIFF at %v, before the hand-over's window (%v from %v): %+v", end, browser.HoldWindow, asked, holds[1])
	}
	u, v := e.sendView(g, hand)
	if st, _, raw := e.view("POST", u+"/send", map[string]any{"digest": v["digest"]}); st != 200 || !strings.Contains(string(raw), `"sent":true`) {
		t.Fatalf("Send it: %d %s", st, raw)
	}
	for _, h := range e.kiff.BrowserHoldsMade()[:2] {
		if !h.Settled || h.Settles != 1 || h.Seconds > h.Bound {
			t.Fatalf("a hold the hand-over's end didn't settle once: %+v", h)
		}
	}
	// Sent at once, inside the call's own window: the hand-over's hold
	// counts nothing.
	if h := e.kiff.BrowserHoldsMade()[1]; h.Seconds != 0 {
		t.Fatalf("a hand-over that ended inside the call's window was counted: %+v", h)
	}

	// Credits for the call but not for the hand-over's window: no hand-over.
	e2, g2 := sendEnv(t)
	e2.s.BrowserHolds = true
	e2.kiff.BrowserCredits = map[string]int64{tenant: 5}
	out, sc := e2.actSend(g2)
	if sc["state"] == "handed" || sc["hand"] != nil || len(e2.b.Arrived) != 0 {
		t.Fatalf("a hand-over KIFF wouldn't hold was made: %s %v", out, sc)
	}
	made := e2.kiff.BrowserHoldsMade()
	if len(made) != 1 || !made[0].Settled {
		t.Fatalf("the call's own hold, once the hand-over was refused: %+v", made)
	}
}

// A product read is a hosted session too: with no credits it's refused the
// same way, and nothing starts.
func TestAProductReadHoldsItsCreditsToo(t *testing.T) {
	e := holdsEnv(t, 0)
	e.s.Product = true
	g, st, out := e.connectTools(browseOpen, productData)
	if st != 200 {
		t.Fatalf("connect: %d %v", st, out)
	}
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Title: "TV", Text: "the page's words", Product: productRead()}}
	sessions := len(e.b.StartedPlain)
	if out, sc := e.call(g, productData, map[string]any{"url": productPage}); code(sc) != browser.CodeBrowserCredits || sc["sent"] != false || len(e.b.StartedPlain) != sessions {
		t.Fatalf("a product read with no credits: %s %v", out, sc)
	}
	e.kiff.BrowserCredits[tenant] = 100
	if out, sc := e.call(g, productData, map[string]any{"url": productPage}); code(sc) != "" {
		t.Fatalf("a product read with credits: %s %v", out, sc)
	}
	if holds := e.kiff.BrowserHoldsMade(); len(holds) != 1 || !holds[0].Settled {
		t.Fatalf("the product read's hold: %+v", holds)
	}
}

// sealerFailing fails Open for one kind of record, or Seal for one, as a KMS
// that can't be reached does; anything else goes to the real sealer.
type sealerFailing struct {
	seal.Sealer
	openKind, sealKind string
}

func (f sealerFailing) Open(ctx context.Context, b []byte, binding map[string]string) ([]byte, error) {
	if binding["kind"] == f.openKind {
		return nil, errors.New("kms down")
	}
	return f.Sealer.Open(ctx, b, binding)
}

func (f sealerFailing) Seal(ctx context.Context, p []byte, binding map[string]string) ([]byte, error) {
	if binding["kind"] == f.sealKind {
		return nil, errors.New("kms down")
	}
	return f.Sealer.Seal(ctx, p, binding)
}

// The account's connector key that won't open is no hold, and never a
// free session: refused as unavailable, and nothing is asked of KIFF.
func TestAConnectorKeyThatWontOpenHoldsNothingAndStartsNothing(t *testing.T) {
	e := holdsEnv(t, 100)
	e.connect()
	e.s.Sealer = sealerFailing{Sealer: e.s.Sealer, openKind: "connector"}
	l, _, err := e.s.takeBrowserLease(context.Background(), tenant, []string{"shop.example"}, time.Now().Add(time.Minute))
	if cr := (*creditsRefusal)(nil); !errors.As(err, &cr) || cr.why != holdUnavailable || l != nil {
		t.Fatalf("a lease with the connector key unopened: %v %v", l, err)
	}
	if holds := e.kiff.BrowserHoldsMade(); len(holds) != 0 {
		t.Fatalf("a hold was asked without the key: %+v", holds)
	}
}

// A hold KIFF made that planque can't keep (its key won't seal) is settled
// at once at nothing, so KIFF's sweep never charges its bound for a session
// that never started; and nothing starts.
func TestAHoldPlanqueCantKeepIsSettledAtNothing(t *testing.T) {
	e := holdsEnv(t, 100)
	g := e.connect()
	e.s.Sealer = sealerFailing{Sealer: e.s.Sealer, sealKind: "browser-hold"}
	started := e.b.Sessions
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserCredits || sc["why"] != holdUnavailable || e.b.Sessions != started {
		t.Fatalf("an open whose hold couldn't be kept: %s %v", out, sc)
	}
	holds := e.kiff.BrowserHoldsMade()
	if len(holds) != 1 || !holds[0].Settled || holds[0].Seconds != 0 || holds[0].Settles != 1 {
		t.Fatalf("the hold planque couldn't keep: %+v", holds)
	}
}

// A lease dropped twice (an end, then a deferred drop) settles each hold
// once.
func TestALeaseDroppedTwiceSettlesOnce(t *testing.T) {
	e := holdsEnv(t, 100)
	e.connect()
	ctx := context.Background()
	l, _, err := e.s.takeBrowserLease(ctx, tenant, []string{"shop.example"}, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	l.Started = true
	e.s.dropBrowserLease(ctx, l)
	e.s.dropBrowserLease(ctx, l)
	if holds := e.kiff.BrowserHoldsMade(); len(holds) != 1 || holds[0].Settles != 1 {
		t.Fatalf("settles after two drops: %+v", holds)
	}
}

// A lease longer than KIFF holds is bounded at KIFF's most, which KIFF
// takes, and the window it pays for ends there; a hand-over past it holds
// from that end. A count is never past a hold's bound.
func TestAHoldIsBoundedAtKIFFsMostAndCountsNoMore(t *testing.T) {
	e := holdsEnv(t, 100)
	e.connect()
	ctx := context.Background()
	now := time.Now()
	e.s.Now = func() time.Time { return now }
	l, _, err := e.s.takeBrowserLease(ctx, tenant, []string{"shop.example"}, now.Add(20*time.Minute))
	if err != nil {
		t.Fatalf("a 20-minute lease: %v", err)
	}
	if h := l.Holds[0]; h.Bound != browserHoldMost || !h.Until.Equal(now.Add(browserHoldMost*time.Second).UTC()) {
		t.Fatalf("the hold of a 20-minute lease: %+v", h)
	}
	if err := e.s.holdHandWindow(ctx, l, now.Add(25*time.Minute)); err != nil || len(l.Holds) != 2 || !l.Holds[1].From.Equal(l.Holds[0].Until) {
		t.Fatalf("a hand-over past the first hold: %v %+v", err, l.Holds)
	}
	// An hour later, each hold counts at most its bound.
	l.Started = true
	e.s.Now = func() time.Time { return now.Add(time.Hour) }
	e.s.dropBrowserLease(ctx, l)
	for _, h := range e.kiff.BrowserHoldsMade() {
		if !h.Settled || h.Asked > h.Bound || h.Settles != 1 {
			t.Fatalf("a hold counted past its bound: %+v", h)
		}
	}
	if made := e.kiff.BrowserHoldsMade(); made[0].Seconds != browserHoldMost {
		t.Fatalf("the first hold's count: %+v", made[0])
	}
}

// A hand-over that ends inside what the call's hold already pays for takes
// no second hold, so a tight balance never refuses it for credits it
// wouldn't use.
func TestAHandOverInsideTheCallsWindowTakesNoSecondHold(t *testing.T) {
	e := holdsEnv(t, 100)
	e.connect()
	ctx := context.Background()
	l, _, err := e.s.takeBrowserLease(ctx, tenant, []string{"shop.example"}, time.Now().Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.holdHandWindow(ctx, l, time.Now().Add(5*time.Minute)); err != nil || len(l.Holds) != 1 {
		t.Fatalf("a hand-over inside the call's window: %v %+v", err, l.Holds)
	}
	if holds := e.kiff.BrowserHoldsMade(); len(holds) != 1 {
		t.Fatalf("holds at KIFF: %+v", holds)
	}
	e.s.dropBrowserLease(ctx, l)
}

// Two hand-overs, with the clock moving: each window starts where the one
// before it ends (its Until), never at From plus a bound that runs from
// when the hold was made, which would leave the time between unpaid.
func TestASecondHandOverStartsWhereTheFirstEnds(t *testing.T) {
	e := holdsEnv(t, 100)
	e.connect()
	ctx := context.Background()
	t0 := time.Now()
	e.s.Now = func() time.Time { return t0 }
	l, _, err := e.s.takeBrowserLease(ctx, tenant, []string{"shop.example"}, t0.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	e.s.Now = func() time.Time { return t0.Add(5 * time.Minute) }
	if err := e.s.holdHandWindow(ctx, l, t0.Add(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	e.s.Now = func() time.Time { return t0.Add(800 * time.Second) }
	if err := e.s.holdHandWindow(ctx, l, t0.Add(1300*time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(l.Holds) != 3 {
		t.Fatalf("holds: %+v", l.Holds)
	}
	for i := 1; i < 3; i++ {
		if !l.Holds[i].From.Equal(l.Holds[i-1].Until) {
			t.Fatalf("hold %d starts at %v, not where hold %d ends (%v): %+v", i, l.Holds[i].From, i-1, l.Holds[i-1].Until, l.Holds)
		}
	}
	// KIFF holds a session once: each window is its own session.
	if l.Holds[1].Session != l.Holds[0].Session+":hand" || l.Holds[2].Session != l.Holds[0].Session+":hand2" {
		t.Fatalf("the windows' sessions: %q %q %q", l.Holds[0].Session, l.Holds[1].Session, l.Holds[2].Session)
	}
	if want := t0.Add(15 * time.Minute).UTC(); !l.Holds[2].From.Equal(want) {
		t.Fatalf("the third window starts at %v, want %v", l.Holds[2].From, want)
	}
	e.s.dropBrowserLease(ctx, l)
}
