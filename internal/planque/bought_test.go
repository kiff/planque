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
// nothing more, and nor does what was asked for by then, where a Card alone lets
// it go: a second one takes a read that says so. A pay its owner approved is
// another matter: they said yes to both.
// Category: money
// Attack: two pays for one request, the second on the read from before the first was known to have ordered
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
		out, ok := e.s.armPay(context.Background(), g, fakes.ShopCheckout, rec, it.Ver, nil, "op_second", true)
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
	t.Run("a yes to what was asked before counts", func(t *testing.T) {
		e := newBrowserEnv(t)
		g := e.connect()
		second := anotherAsk(l, "op_second")
		e.asked(g, second, start)
		pay, runner := boughtOnce(t, e, g, l, start, known)
		e.nowIs(start.Add(time.Hour))
		if out, sc := e.describePay(g, second.op, second.again, second.args); sc["browser_block"] == nil {
			t.Fatalf("described again: %s", out)
		}
		if op, sc := pay(second, "pc_2", byOwner); op != OpUnknown || len(runner.ids) != 2 {
			t.Fatalf("paid: %s %v", op, sc)
		}
	})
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
	if _, done, err := e.s.paysBeside(ctx, g, fakes.ShopCheckout, nil, ""); err != nil || done == nil {
		t.Fatalf("its mark: %v, %v", done, err)
	}
}
