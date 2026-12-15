package planque

import (
	"context"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
)

func grantsOf(places []linePlace) []string {
	var g []string
	for _, p := range places {
		g = append(g, p.Grant)
	}
	return g
}

// The line takes accounts in turn: one place for each waiting account a
// round, each account's own in the order they joined, so one account's many
// places never hold another's behind them all.
func TestTheLineTakesAccountsInTurn(t *testing.T) {
	places := []linePlace{
		{Grant: "a1", Tenant: "t_a", Joined: 1}, {Grant: "a2", Tenant: "t_a", Joined: 2},
		{Grant: "b1", Tenant: "t_b", Joined: 3}, {Grant: "a3", Tenant: "t_a", Joined: 4},
		{Grant: "c1", Tenant: "t_c", Joined: 5}, {Grant: "b2", Tenant: "t_b", Joined: 6},
	}
	got := grantsOf(lineOrder(places))
	want := []string{"a1", "b1", "c1", "a2", "b2", "a3"}
	if len(got) != len(want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order %v, want %v", got, want)
		}
	}
}

// A session waits while a place ahead of it waits for one of its sites, or
// while as many places ahead of it wait for a task as there are spare tasks;
// one with no place is behind every place.
func TestASessionWaitsForTheTurnsAheadOfIt(t *testing.T) {
	order := []linePlace{
		{Grant: "a1", Tenant: "t_a", Sites: []string{"shop.example"}},
		{Grant: "b1", Tenant: "t_b", Task: true},
	}
	if ok, place := lineTurn(order, "a1", []string{"shop.example"}, 1); !ok || place != 1 {
		t.Fatalf("the first place: %v %d", ok, place)
	}
	if ok, place := lineTurn(order, "new", []string{"shop.example"}, 9); ok || place != 3 {
		t.Fatalf("a newcomer on a site a place waits for: %v %d", ok, place)
	}
	if ok, _ := lineTurn(order, "new", []string{"other.example"}, 1); ok {
		t.Fatal("a newcomer went ahead of a place waiting for a task, with one spare")
	}
	if ok, _ := lineTurn(order, "new", []string{"other.example"}, 2); !ok {
		t.Fatal("a newcomer on another site was held with spare tasks left")
	}
}

// lineSiteHeld holds shop.example's lease for another account's session.
func lineSiteHeld(t *testing.T, e *browserEnv) *browserLease {
	t.Helper()
	l, _, err := e.s.takeBrowserSlot(context.Background(), "t_other", []string{"shop.example"}, e.s.now().Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func lineEnv(t *testing.T, credits int64) *browserEnv {
	t.Helper()
	e := holdsEnv(t, credits)
	e.s.BrowserWarm = true
	return e
}

// A session that finds its site held is refused busy with nothing sent, in
// the line: its place, why it waits and when to try again. Its place was
// taken after KIFF's check of its bound, and is kept for its grant.
func TestASessionWaitingForItsSiteIsToldItsPlace(t *testing.T) {
	e := lineEnv(t, 100)
	g := e.connect()
	lineSiteHeld(t, e)
	started := e.b.Sessions
	_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != browser.CodeBrowserBusy || sc["place"] != float64(1) || sc["reason"] != lineReasonWaiting || sc["sent"] != false {
		t.Fatalf("refusal: %v", sc)
	}
	if ra, _ := sc["retry_after"].(float64); ra < lineRetryLeast.Seconds() || ra > lineRetryMost.Seconds() {
		t.Fatalf("retry_after %v", sc["retry_after"])
	}
	if e.b.Sessions != started {
		t.Fatal("a session started while waiting")
	}
	if checks := e.kiff.BrowserChecks; len(checks) != 1 || len(checks[0]) != 1 {
		t.Fatalf("KIFF's checks: %v", checks)
	}
	if places, _ := e.s.lineRead(context.Background(), e.s.now()); len(places) != 1 || places[0].Grant != g.ID || places[0].Tenant != tenant {
		t.Fatalf("places: %+v", places)
	}
}

// A grant's next call keeps the place it had, without a second check, and
// takes its lease once the site is free, leaving the line.
func TestARetryKeepsItsPlaceAndTakesItsTurn(t *testing.T) {
	e := lineEnv(t, 100)
	g := e.connect()
	held := lineSiteHeld(t, e)
	e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); sc["place"] != float64(1) {
		t.Fatalf("the retry's place: %v", sc)
	}
	if n := len(e.kiff.BrowserChecks); n != 1 {
		t.Fatalf("KIFF checked %d times for one place", n)
	}
	e.s.dropBrowserLease(context.Background(), held)
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("its turn: %s %v", out, sc)
	}
	if places, _ := e.s.lineRead(context.Background(), e.s.now()); len(places) != 0 {
		t.Fatalf("still in line: %+v", places)
	}
}

// An account whose credits don't cover a place never joins the line: it's
// refused for credits, and nothing waits for it.
func TestAPlaceTheCreditsDontCoverIsNeverTaken(t *testing.T) {
	e := lineEnv(t, 0)
	g := e.connect()
	lineSiteHeld(t, e)
	if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserCredits {
		t.Fatalf("refusal: %v", sc)
	}
	if places, _ := e.s.lineRead(context.Background(), e.s.now()); len(places) != 0 {
		t.Fatalf("places: %+v", places)
	}
}

// KIFF not answering the check is no credit: refused, and no place.
func TestACheckKIFFDoesntAnswerTakesNoPlace(t *testing.T) {
	e := lineEnv(t, 100)
	e.kiff.BrowserHoldsDown = true
	g := e.connect()
	lineSiteHeld(t, e)
	if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserCredits {
		t.Fatalf("refusal: %v", sc)
	}
	if places, _ := e.s.lineRead(context.Background(), e.s.now()); len(places) != 0 {
		t.Fatalf("places: %+v", places)
	}
}

// A place behind another for the same site doesn't take it when it frees:
// the place ahead does.
func TestANewcomerDoesntTakeASiteAPlaceAheadWaitsFor(t *testing.T) {
	e := lineEnv(t, 100)
	first := e.connect()
	held := lineSiteHeld(t, e)
	e.call(first, browseOpen, map[string]any{"url": fakes.ShopItem})
	second := e.connectAs("agt_second_taf")
	if _, sc := e.call(second, named(second, browseOpen), map[string]any{"url": fakes.ShopItem}); sc["place"] != float64(2) {
		t.Fatalf("the second place: %v", sc)
	}
	e.s.dropBrowserLease(context.Background(), held)
	if _, sc := e.call(second, named(second, browseOpen), map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserBusy {
		t.Fatalf("the second took the site ahead of the first: %v", sc)
	}
	if out, sc := e.call(first, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the first's turn: %s %v", out, sc)
	}
}

// The second place an account takes is checked with its first: the places
// an account adds are bounded by its credits.
func TestAnAccountsPlacesAreCheckedTogether(t *testing.T) {
	e := lineEnv(t, 100)
	lineSiteHeld(t, e)
	e.call(e.connect(), browseOpen, map[string]any{"url": fakes.ShopItem})
	second := e.connectAs("agt_second_taf")
	e.call(second, named(second, browseOpen), map[string]any{"url": fakes.ShopItem})
	checks := e.kiff.BrowserChecks
	if len(checks) != 2 || len(checks[1]) != 2 {
		t.Fatalf("checks %v: the second place's check carries the first's bound too", checks)
	}
}

// A place lapses once its grant stops calling, freeing the line.
func TestAPlaceLapses(t *testing.T) {
	e := lineEnv(t, 100)
	now := time.Now()
	e.s.Now = func() time.Time { return now }
	g := e.connect()
	lineSiteHeld(t, e)
	e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	now = now.Add(2*lineRetryMost + time.Second)
	if places, _ := e.s.lineRead(context.Background(), now); len(places) != 0 {
		t.Fatalf("a place outlived its lapse: %+v", places)
	}
}

// Places count as waiting in the setter's count.
func TestThePoolCountsTheLine(t *testing.T) {
	e := lineEnv(t, 100)
	set := &fakeSetter{}
	e.s.BrowserSetter = set
	lineSiteHeld(t, e)
	e.call(e.connect(), browseOpen, map[string]any{"url": fakes.ShopItem})
	if got := set.counts(); len(got) == 0 || got[len(got)-1] != 2 {
		t.Fatalf("asked %v, want 2 (one waiting, one spare)", got)
	}
}

// With browser holds off, there's no line: today's busy answer, no place.
func TestNoLineWithHoldsOff(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.BrowserWarm = true
	g := e.connect()
	lineSiteHeld(t, e)
	_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != browser.CodeBrowserBusy || sc["place"] != nil {
		t.Fatalf("refusal: %v", sc)
	}
	if places, _ := e.s.lineRead(context.Background(), e.s.now()); len(places) != 0 {
		t.Fatalf("places: %+v", places)
	}
}

func TestOrdinals(t *testing.T) {
	for n, want := range map[int]string{1: "1st", 2: "2nd", 3: "3rd", 4: "4th", 11: "11th", 12: "12th", 13: "13th", 21: "21st", 22: "22nd", 103: "103rd", 111: "111th"} {
		if got := ordinal(n); got != want {
			t.Errorf("%d: %s, want %s", n, got, want)
		}
	}
}

// A session the worker had no task for is back in the line, waiting for a
// task, with its place: never told the browser is down.
func TestASessionNoTaskTookWaitsForATask(t *testing.T) {
	e := lineEnv(t, 100)
	defer func(w time.Duration) { browserSettleWait = w }(browserSettleWait)
	browserSettleWait = 0
	e.b.Busy = true
	g := e.connect()
	_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != browser.CodeBrowserBusy || sc["place"] != float64(1) || sc["sent"] != false {
		t.Fatalf("refusal: %v", sc)
	}
	places, _ := e.s.lineRead(context.Background(), e.s.now())
	if len(places) != 1 || !places[0].Task {
		t.Fatalf("places: %+v", places)
	}
	// Its credits were held for the start, and settled at nothing when it
	// didn't start.
	for _, h := range e.kiff.BrowserHoldsMade() {
		if !h.Settled || h.Seconds != 0 {
			t.Fatalf("hold: %+v", h)
		}
	}
}

// While another of the account's sessions is being checked, a new one waits
// with no place and no check of its own: two asks at once never both pass
// against the same credits.
func TestAnAccountsChecksTakeTurns(t *testing.T) {
	e := lineEnv(t, 100)
	g := e.connect()
	lineSiteHeld(t, e)
	now := e.s.now()
	if err := e.s.KV.Put(context.Background(), store.Item{PK: pkLine, SK: skLineLock(tenant), Doc: []byte("{}"), Ver: 1,
		Lease: now.Add(lineLockFor).UnixMilli(), TTL: now.Add(time.Hour).Unix()}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserBusy {
		t.Fatalf("refusal: %v", sc)
	}
	if n := len(e.kiff.BrowserChecks); n != 0 {
		t.Fatalf("checked %d times under another's lock", n)
	}
	if places, _ := e.s.lineRead(context.Background(), now); len(places) != 0 {
		t.Fatalf("places: %+v", places)
	}
}
