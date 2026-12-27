package planque

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/payjob"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// On whose word a purchase is paid.
var byOwner, byCard = permit.Permit{Approval: "exc_1"}, permit.Permit{DecidedBy: permit.DecidedByCard}

// boughtOnce buys the shared checkout through a purchase's case at start, whose
// task reports at known that it ordered, and answers what pays a later case.
func boughtOnce(t *testing.T, e *browserEnv, g *Grant, l lateYes, start, known time.Time) (pay func(l lateYes, name string, by permit.Permit) (string, map[string]any), runner *countRunner) {
	t.Helper()
	ctx := context.Background()
	runner = &countRunner{}
	e.s.Pay = runner
	pay = func(l lateYes, name string, by permit.Permit) (string, map[string]any) {
		t.Helper()
		now := e.s.now()
		var rec checkoutRecord
		it, err := getDoc(ctx, e.kv, tenantPK(tenant), skCheckout(g.ID, l.args["url"].(string)), &rec)
		if err != nil {
			t.Fatal(err)
		}
		card := issuedCard{Card: "ic_" + name, Tenant: tenant, Case: name, Version: 1, Ends: now.Add(time.Hour), Made: now}
		if err := putDoc(ctx, e.kv, store.Item{PK: pkIssuing, SK: skCaseCard(tenant, name, 1)}, card, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		args := browserArgs{URL: l.args["url"].(string), Purchase: &purchaseArg{CardID: "ic_" + name, Checkout: rec.Checkout,
			Lease: payjob.Lease{Tenant: tenant, Case: name, Version: 1, Holder: l.op, Amount: 250, Currency: "EUR", Host: "shop.example"}}}
		by.Op, by.PinsSigned, by.Pins = l.op+payOpSuffix, true, map[string]any{PinApprovedMinor: "250", PinApprovedCurrency: "EUR"}
		op, out := e.s.browsePay(ctx, g, by, args, rec, it.Ver)
		_, sc := textOf(out)
		return op, sc
	}
	e.asked(g, l, start)
	if op, sc := pay(l, "pc_1", byOwner); op != OpUnknown || len(runner.ids) != 1 {
		t.Fatalf("the first purchase: %s %v", op, sc)
	}
	e.nowIs(known)
	_, token, err := e.s.claimAssignment(ctx, runner.ids[0], "arn:aws:sts::1:assumed-role/r/x")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.reportPay(ctx, runner.ids[0], "arn:aws:sts::1:assumed-role/r/x", token, payjob.PayResult{Outcome: "ordered"}); err != nil {
		t.Fatal(err)
	}
	return pay, runner
}

func anotherAsk(l lateYes, op string) lateYes {
	return lateYes{op: op, asked: op + ":describe", again: op + ":describe:2", args: maps.Clone(l.args)}
}

// "One more of the same", minutes after the first went through: the checkout
// gives its total again, says that it was bought and since when that's known,
// and a new ask is paid.
func TestTheSameThingsAreBoughtOnceMore(t *testing.T) {
	for name, by := range map[string]permit.Permit{"its owner says yes": byOwner, "its Card lets it go": byCard} {
		t.Run(name, func(t *testing.T) {
			e, l := newBrowserEnv(t), sharedLateYes(t)
			g := e.connect()
			start := time.Now().Truncate(time.Second)
			known := start.Add(25 * time.Second)
			pay, runner := boughtOnce(t, e, g, l, start, known)

			second, at := anotherAsk(l, "op_second"), start.Add(7*time.Minute)
			e.nowIs(at)
			out, sc := e.callOn(g, "", "", at, "browse_checkout", map[string]any{"url": l.args["url"]})
			said, _ := sc["bought"].(string)
			if sc["total"] != "2.50" || !strings.Contains(said, known.UTC().Format(time.RFC3339)) {
				t.Fatalf("read again: %s", out)
			}
			e.asked(g, second, at)
			if op, sc := pay(second, "pc_2", by); op != OpUnknown || len(runner.ids) != 2 {
				t.Fatalf("the second purchase: %s %v", op, sc)
			}
		})
	}
}

// What was read before the first purchase was known to have gone through buys
// nothing more, and nor does what was asked for by then, whoever lets it go: a
// second one takes a read that says so. Two yeses to one cart, neither card
// telling of the other, can be one notice answered twice.
// Category: money
// Attack: two pays for one request, the second on the read from before the first was known to have ordered, on its owner's yes or on their Card
// Refused: already_bought, and no pay is handed over
func TestAReadFromBeforeAPurchaseBuysNothingMore(t *testing.T) {
	l := sharedLateYes(t)
	start := time.Now().Truncate(time.Second)
	known := start.Add(25 * time.Second)
	t.Run("a new ask on the old read", func(t *testing.T) {
		e := newBrowserEnv(t)
		g := e.connect()
		boughtOnce(t, e, g, l, start, known)
		second := anotherAsk(l, "op_second")
		e.nowIs(start.Add(time.Minute))
		if out, sc := e.describePay(g, second.op, second.asked, second.args); code(sc) != browser.CodeAlreadyBought || sc["browser_block"] != nil {
			t.Fatalf("described: %s", out)
		}
	})
	t.Run("a pay nobody was asked about, on the old read", func(t *testing.T) {
		e := newBrowserEnv(t)
		g := e.connect()
		boughtOnce(t, e, g, l, start, known)
		e.nowIs(start.Add(time.Minute))
		var rec checkoutRecord
		it, err := getDoc(context.Background(), e.kv, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
		if err != nil {
			t.Fatal(err)
		}
		out, ok := e.s.armPay(context.Background(), g, fakes.ShopCheckout, rec, it.Ver, nil, "op_second")
		if _, sc := textOf(out); ok || code(sc) != browser.CodeAlreadyBought {
			t.Fatalf("armed: %v %v", ok, out)
		}
	})
	t.Run("asked for before, and let go by its Card alone", func(t *testing.T) {
		e := newBrowserEnv(t)
		g := e.connect()
		second := anotherAsk(l, "op_second")
		second.args["url"] = fakes.ShopCheckout + "?checkout_session_id=cs_2"
		e.asked(g, second, start)
		pay, runner := boughtOnce(t, e, g, l, start, known)
		e.nowIs(start.Add(time.Minute))
		if op, sc := pay(second, "pc_2", byCard); op != OpNotSent || code(sc) != browser.CodeAlreadyBought || len(runner.ids) != 1 {
			t.Fatalf("paid: %s %v", op, sc)
		}
	})
	t.Run("asked for before, and its owner said yes to both", func(t *testing.T) {
		e := newBrowserEnv(t)
		g := e.connect()
		second := anotherAsk(l, "op_second")
		second.args["url"] = fakes.ShopCheckout + "?checkout_session_id=cs_2"
		e.asked(g, second, start)
		pay, runner := boughtOnce(t, e, g, l, start, known)
		e.nowIs(start.Add(time.Minute))
		if op, sc := pay(second, "pc_2", byOwner); op != OpNotSent || code(sc) != browser.CodeAlreadyBought || len(runner.ids) != 1 {
			t.Fatalf("paid: %s %v", op, sc)
		}
		e.nowIs(start.Add(time.Hour))
		if out, sc := e.describePay(g, second.op, second.again, second.args); code(sc) != browser.CodeAlreadyBought || sc["browser_block"] != nil {
			t.Fatalf("described again: %s", out)
		}
	})
	t.Run("known by then, and its read didn't tell of it", func(t *testing.T) {
		e := newBrowserEnv(t)
		g := e.connect()
		boughtOnce(t, e, g, l, start, known)
		second, at := anotherAsk(l, "op_second"), start.Add(time.Minute)
		e.nowIs(at)
		e.callOn(g, "", "", at, "browse_checkout", map[string]any{"url": l.args["url"]})
		var rec checkoutRecord
		it, err := getDoc(context.Background(), e.kv, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
		if err != nil || !rec.Named.Equal(known) {
			t.Fatalf("the read told of %v, %v", rec.Named, err)
		}
		rec.Named = time.Time{}
		if err := putDoc(context.Background(), e.kv, it, rec, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		if out, sc := e.describePay(g, second.op, second.asked, second.args); code(sc) != browser.CodeAlreadyBought || sc["browser_block"] != nil {
			t.Fatalf("described: %s", out)
		}
		// Nor does it go with nobody asked.
		it, _ = getDoc(context.Background(), e.kv, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
		out, ok := e.s.armPay(context.Background(), g, fakes.ShopCheckout, rec, it.Ver, nil, "op_third")
		if _, sc := textOf(out); ok || code(sc) != browser.CodeAlreadyBought {
			t.Fatalf("armed: %v %v", ok, out)
		}
	})
	// The first one's end came between the look for others and the moment the
	// asking was kept, so it's older than an asking that doesn't tell of it.
	t.Run("known just as it was asked for, and its owner said yes to both", func(t *testing.T) {
		e := newBrowserEnv(t)
		g := e.connect()
		second := anotherAsk(l, "op_second")
		second.args["url"] = fakes.ShopCheckout + "?checkout_session_id=cs_2"
		e.asked(g, second, start)
		pay, runner := boughtOnce(t, e, g, l, start, known)
		var was askedPay
		it, err := getDoc(context.Background(), e.kv, tenantPK(tenant), skAsked(g, second.op), &was)
		if err != nil || !was.Named.IsZero() {
			t.Fatalf("asked: %+v, %v", was, err)
		}
		was.At = known.Add(time.Second)
		if err := putDoc(context.Background(), e.kv, it, was, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		e.nowIs(start.Add(time.Minute))
		if op, sc := pay(second, "pc_2", byOwner); op != OpNotSent || code(sc) != browser.CodeAlreadyBought || len(runner.ids) != 1 {
			t.Fatalf("paid: %s %v", op, sc)
		}
		e.nowIs(start.Add(time.Hour))
		if out, sc := e.describePay(g, second.op, second.again, second.args); code(sc) != browser.CodeAlreadyBought || sc["browser_block"] != nil {
			t.Fatalf("described again: %s", out)
		}
	})
}

// A checkout that lists nothing can't say what it sells, so it's held beside
// any pay at its shop, under whatever address, and beside none at another.
// Category: money
// Attack: the cart an unknown pay may have bought, on a new address with no lines read
// Refused: outcome_unknown
func TestACheckoutThatListsNothingIsHeldByItsShop(t *testing.T) {
	ctx := context.Background()
	e, l := newBrowserEnv(t), sharedLateYes(t)
	g := e.connect()
	start := time.Now().Truncate(time.Second)
	e.b.LoseAnswer = true
	e.payNow(g, l, e.asked(g, l, start), start)
	for name, c := range map[string]struct {
		url   string
		lines []browser.Line
		held  bool
	}{
		"another address, nothing listed":   {fakes.ShopCheckout + "?checkout_session_id=cs_2", nil, true},
		"another address, an empty list":    {fakes.ShopCheckout + "?checkout_session_id=cs_2", []browser.Line{}, true},
		"another address, something else":   {fakes.ShopCheckout + "?checkout_session_id=cs_2", []browser.Line{{Item: "Paper", Quantity: 1}}, false},
		"another shop, nothing listed":      {fakes.OtherSite, nil, false},
		"the same address, something else":  {fakes.ShopCheckout, []browser.Line{{Item: "Paper", Quantity: 1}}, false},
		"the shop's other host, no listing": {"https://pay.shop.example/c/2", nil, true},
	} {
		lost, _, err := e.s.paysBeside(ctx, g, sameThings(c.url, c.lines), "")
		if err != nil || (lost != nil) != c.held {
			t.Errorf("%s: held %v, %v", name, lost != nil, err)
		}
	}
	// And the other way round: a pay that listed nothing holds any at its shop.
	e = newBrowserEnv(t)
	g = e.connect()
	e.callOn(g, "", "", start, "browse_checkout", map[string]any{"url": l.args["url"]})
	var rec checkoutRecord
	it, err := getDoc(ctx, e.kv, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
	if err != nil {
		t.Fatal(err)
	}
	rec.Checkout.Lines = nil
	if out, ok := e.s.armPay(ctx, g, fakes.ShopCheckout, rec, it.Ver, nil, "op_bare"); !ok {
		t.Fatalf("armed: %v", out)
	}
	var bare payMark
	if _, err := getDoc(ctx, e.kv, tenantPK(tenant), skPayMark(g.ID, "op_bare"), &bare); err != nil {
		t.Fatal(err)
	}
	if !sameThings(fakes.ShopCheckout, []browser.Line{{Item: "Paper", Quantity: 1}})(bare) || sameThings(fakes.OtherSite, []browser.Line{{Item: "Paper", Quantity: 1}})(bare) {
		t.Error("a pay that listed nothing")
	}
}

// What a pay is asked on is kept once: asked again as it was, it's described
// again; asked again on something else, it isn't, and the first asking stands.
// Category: money
// Attack: a second first asking of one pay, after its cart changed, so that the yes to the first pays the second
// Refused: checkout_changed, and what was asked first is still what's kept
func TestWhatAPayIsAskedOnIsKeptOnce(t *testing.T) {
	ctx := context.Background()
	e, l := newBrowserEnv(t), sharedLateYes(t)
	g := e.connect()
	start := time.Now().Truncate(time.Second)
	kept := func() (was askedPay) {
		t.Helper()
		if _, err := getDoc(ctx, e.kv, tenantPK(tenant), skAsked(g, l.op), &was); err != nil {
			t.Fatal(err)
		}
		return was
	}
	e.asked(g, l, start)
	first := kept()
	at := start.Add(time.Minute)
	e.nowIs(at)
	if out, sc := e.describePay(g, l.op, l.asked, l.args); sc["browser_block"] == nil || kept() != first {
		t.Fatalf("asked again as it was: %s, kept %+v", out, kept())
	}
	// A gateway that lost the answer asks once more, and so does planque where
	// it kept none.
	var rec checkoutRecord
	it, err := getDoc(ctx, e.kv, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
	if err != nil {
		t.Fatal(err)
	}
	ask := browserArgs{URL: fakes.ShopCheckout, Ref: l.args["ref"].(string)}
	if same, err := e.s.keepAsked(ctx, g, l.op, ask, rec); !same || err != nil || kept() != first {
		t.Fatalf("asked again as it was, with no answer kept: %v, %v, kept %+v", same, err, kept())
	}
	// Its read telling of a purchase that the first one didn't is another
	// question, though the checkout is the same.
	told := rec
	told.Named = at
	if same, err := e.s.keepAsked(ctx, g, l.op, ask, told); same || err != nil || kept() != first {
		t.Fatalf("asked again, told of a purchase: %v, %v, kept %+v", same, err, kept())
	}
	rec.Checkout.Lines[0].Item = "Paper"
	if err := putDoc(ctx, e.kv, it, rec, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if same, err := e.s.keepAsked(ctx, g, l.op, ask, rec); same || err != nil || kept() != first {
		t.Fatalf("asked again on something else: %v, %v, kept %+v", same, err, kept())
	}
	if _, _, err := e.kv.Delete(ctx, tenantPK(tenant), "OP#"+g.ID+"#"+l.asked); err != nil {
		t.Fatal(err)
	}
	if out, sc := e.describePay(g, l.op, l.asked, l.args); code(sc) != browser.CodeCheckoutChanged || sc["browser_block"] != nil || kept() != first {
		t.Fatalf("described on something else: %s, kept %+v", out, kept())
	}
}

// A pay in the browser itself, known to have ordered, says the same.
func TestADirectPayThatOrderedIsBought(t *testing.T) {
	e, l := newBrowserEnv(t), sharedLateYes(t)
	g := e.connect()
	start := time.Now().Truncate(time.Second)
	if out, sc := e.payNow(g, l, e.asked(g, l, start), start); code(sc) != "" || len(e.b.Orders) != 1 {
		t.Fatalf("the first: %s (orders %v)", out, e.b.Orders)
	}
	at := start.Add(time.Minute)
	e.nowIs(at)
	if out, sc := e.callOn(g, "", "", at, "browse_checkout", map[string]any{"url": l.args["url"]}); sc["total"] != "2.50" || sc["bought"] == nil {
		t.Fatalf("read again: %s", out)
	}
}

// A purchase known to have gone through isn't undone by a word.
// Category: money
// Attack: "it wasn't ordered" said of a pay that's known to have ordered
// Refused: its card isn't ended, and its mark stands
func TestAWordDoesntUndoAPurchaseThatWentThrough(t *testing.T) {
	ctx := context.Background()
	e, l := newBrowserEnv(t), sharedLateYes(t)
	g := e.connect()
	start := time.Now().Truncate(time.Second)
	boughtOnce(t, e, g, l, start, start.Add(25*time.Second))
	e.nowIs(start.Add(30 * time.Minute))
	if kept, refused := e.s.settlePays(ctx, g, []string{l.op}); refused != nil || len(kept) != 0 {
		t.Fatalf("settled: %v %v", kept, refused)
	}
	var card issuedCard
	if _, err := getDoc(ctx, e.kv, pkIssuing, skCaseCard(tenant, "pc_1", 1), &card); err != nil || !card.EndedAt.IsZero() {
		t.Fatalf("the card: %+v, %v", card, err)
	}
	if _, done, err := e.s.paysBeside(ctx, g, onCheckout(fakes.ShopCheckout), ""); err != nil || done == nil {
		t.Fatalf("its mark: %v, %v", done, err)
	}
}

// A page may list a cart anew in another order: what's bought is each item and
// how many, and nothing of where it stood.
// Category: money
// Attack: a pay for what an unknown one may have bought, its lines the other way round
// Refused: the unknown pay is found, and stands before the new one
func TestTheSameThingsInAnotherOrderAreTheSamePurchase(t *testing.T) {
	ctx := context.Background()
	e := newBrowserEnv(t)
	g := e.connect()
	first := []browser.Line{{Item: "Pens", Quantity: 1, Price: "2.50"}, {Item: "Ink", Quantity: 2, Price: "4.00"}, {Item: "Pens", Quantity: 3, Price: "6.00"}}
	mark := payMark{At: time.Now(), Salt: "salt", Shop: bought("salt", fakes.ShopCheckout, nil), Buys: bought("salt", fakes.ShopCheckout, first)}
	if err := putDoc(ctx, e.kv, store.Item{PK: tenantPK(tenant), SK: skPayMark(g.ID, "op_first")}, mark, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		lines []browser.Line
		same  bool
	}{
		"as they stood":        {first, true},
		"the other way round":  {[]browser.Line{first[2], first[1], first[0]}, true},
		"one more of the ink":  {[]browser.Line{first[2], {Item: "Ink", Quantity: 3}, first[0]}, false},
		"the counts exchanged": {[]browser.Line{{Item: "Ink", Quantity: 1}, {Item: "Pens", Quantity: 2}, first[2]}, false},
		"nothing listed":       {nil, true},
	} {
		if lost, _, err := e.s.paysBeside(ctx, g, sameThings(fakes.ShopCheckout, c.lines), ""); err != nil || (lost != nil) != c.same {
			t.Errorf("%s: found %v, %v, want the same things: %v", name, lost != nil, err, c.same)
		}
	}
}
