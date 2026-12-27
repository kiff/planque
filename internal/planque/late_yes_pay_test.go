package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/payjob"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// lateYes is a pay as KIFF makes it, by the case both systems keep
// (checkout-v2.json): the call, the describe it's asked on, and the one KIFF
// makes when its owner's answer comes after that read has run out.
type lateYes struct {
	op, asked, again string
	args             map[string]any
}

func sharedLateYes(t *testing.T) lateYes {
	t.Helper()
	raw, err := os.ReadFile("testdata/checkout-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Pay struct {
			Op, URL, Ref string
		}
		Ops struct{ Valid []string } `json:"describe_ops"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Ops.Valid) < 2 {
		t.Fatalf("the shared case: %v", err)
	}
	return lateYes{op: v.Pay.Op, asked: v.Ops.Valid[0], again: v.Ops.Valid[1], args: map[string]any{"url": v.Pay.URL, "ref": v.Pay.Ref}}
}

// nowIs sets planque's clock and the table's.
func (e *browserEnv) nowIs(now time.Time) {
	e.clock(func() time.Time { return now })
	e.kv.Now = func() time.Time { return now }
}

// askedToPay reads the shop's checkout and has the pay described, as when its
// owner is asked.
func (e *browserEnv) askedToPay(g *Grant, l lateYes, at time.Time) {
	e.t.Helper()
	e.nowIs(at)
	if _, sc := e.callOn(g, "", "", at, "browse_checkout", map[string]any{"url": l.args["url"]}); sc["total"] != "2.50" {
		e.t.Fatalf("read: %v", sc)
	}
	e.payPermit(g, fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browsePay, Sub: g.Request.Agent, Op: l.op, Args: mustJSON(l.args), IssuedAt: at})
}

// asked reads the checkout, has the pay described, and answers its block.
func (e *browserEnv) asked(g *Grant, l lateYes, at time.Time) map[string]any {
	e.t.Helper()
	e.askedToPay(g, l, at)
	_, sc := e.describePay(g, l.op, l.asked, maps.Clone(l.args))
	block, _ := sc["browser_block"].(map[string]any)
	if block == nil {
		e.t.Fatalf("described: %v", sc)
	}
	return block
}

// payNow is the approved pay, sent once it's described.
func (e *browserEnv) payNow(g *Grant, l lateYes, block map[string]any, at time.Time) (string, map[string]any) {
	e.t.Helper()
	var b checkoutBlock
	if err := json.Unmarshal(mustJSON(block["block"]), &b); err != nil {
		e.t.Fatal(err)
	}
	raw := mustJSON(map[string]any{"url": l.args["url"], "ref": l.args["ref"], IdempotencyArg: l.op})
	return textOf(e.s.call(context.Background(), g, browsePay, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browsePay, Sub: g.Request.Agent,
		Op: l.op, Args: raw, IssuedAt: at, Approval: "exc_late", Pins: map[string]any{PinApprovedMinor: json.Number(jsonInt(b.TotalMinor)).String(), PinApprovedCurrency: b.Currency}})))
}

func jsonInt(n int64) string { b, _ := json.Marshal(n); return string(b) }

// A yes can come long after the checkout was read, and its pay goes on only
// where a fresh read shows what the owner was asked about.
// Category: money
// Attack: a pay approved on one total, one address or one shop, sent on another
// Refused: checkout_changed, no block to decide on, and no order
func TestALateYesPaysOnlyWhatWasAsked(t *testing.T) {
	l := sharedLateYes(t)
	other := &browser.Address{Name: "Ana", Line1: "2 rue du Port", PostalCode: "13002", City: "Marseille", Country: "FR"}
	home := &browser.Address{Name: "Ana", Line1: "12 rue des Lilas", PostalCode: "75011", City: "Paris", Country: "FR"}
	page := func(e *browserEnv, change func(*browser.Checkout)) {
		p := e.b.PageOf(fakes.ShopCheckout)
		co := *p.Checkout
		co.Lines = slices.Clone(co.Lines)
		change(&co)
		p.Checkout = &co
		e.b.Pages = map[string]browser.Page{fakes.ShopCheckout: p}
	}
	for name, c := range map[string]struct {
		change func(*browserEnv)
		code   string
	}{
		"the same":         {func(*browserEnv) {}, ""},
		"a cent more":      {func(e *browserEnv) { e.b.Total = "2.51" }, browser.CodeCheckoutChanged},
		"a cent less":      {func(e *browserEnv) { e.b.Total = "2.49" }, browser.CodeCheckoutChanged},
		"another item":     {func(e *browserEnv) { e.b.LineItem = "Red pen" }, browser.CodeCheckoutChanged},
		"another quantity": {func(e *browserEnv) { page(e, func(co *browser.Checkout) { co.Lines[0].Quantity = 1 }) }, browser.CodeCheckoutChanged},
		"another address":  {func(e *browserEnv) { e.b.Delivery = other }, browser.CodeCheckoutChanged},
		"no address":       {func(e *browserEnv) { e.b.Delivery = nil }, browser.CodeCheckoutChanged},
		"another shop's name": {func(e *browserEnv) {
			page(e, func(co *browser.Checkout) { co.Merchant = &browser.Merchant{Name: "Another shop"} })
		}, browser.CodeCheckoutChanged},
		"another currency": {func(e *browserEnv) { e.b.Currency = "USD" }, browser.CodeCurrencyOther},
	} {
		for _, late := range []time.Duration{16 * time.Minute, 25 * time.Hour, 6 * 24 * time.Hour} {
			t.Run(name+" after "+late.String(), func(t *testing.T) {
				e := newBrowserEnv(t)
				g := e.connect()
				e.b.Delivery = home
				start := time.Now().Truncate(time.Second)
				e.askedToPay(g, l, start)
				yes := start.Add(late)
				e.nowIs(yes)
				c.change(e)
				sessions := e.b.Sessions
				out, sc := e.describePay(g, l.op, l.again, map[string]any{"url": l.args["url"], "ref": l.args["ref"]})
				block, _ := sc["browser_block"].(map[string]any)
				if code(sc) != c.code || (block != nil) != (c.code == "") || len(e.b.Orders) != 0 {
					t.Fatalf("described again: %s (block %v, orders %v)", out, block != nil, e.b.Orders)
				}
				if e.b.Sessions != sessions+1 {
					t.Fatalf("the checkout was read %d times", e.b.Sessions-sessions)
				}
				if c.code != "" {
					return
				}
				var b checkoutBlock
				if err := json.Unmarshal(mustJSON(block["block"]), &b); err != nil || !b.ReadAt.Equal(yes) || b.TotalMinor != 250 {
					t.Fatalf("the block is of %v, for %d", b.ReadAt, b.TotalMinor)
				}
				if out, sc := e.payNow(g, l, block, yes); code(sc) != "" || len(e.b.Orders) != 1 {
					t.Fatalf("the pay: %s (orders %v)", out, e.b.Orders)
				}
			})
		}
	}
}

// A purchase approved late is paid through its case, on the checkout as it was
// read again: once, for what was asked, and not beside another pay for the same
// things that began since that read.
// Category: money
// Attack: the case's pay on the read its owner was asked on, or beside a pay nobody knows the end of
// Refused: checkout_changed or outcome_unknown, and no pay is handed over
func TestALateYesPaysItsCaseOnTheFreshRead(t *testing.T) {
	ctx := context.Background()
	l := sharedLateYes(t)
	for name, c := range map[string]struct {
		describe, beside bool
		code             string
	}{
		"on the fresh read":              {true, false, ""},
		"on the read it was asked on":    {false, false, browser.CodeCheckoutChanged},
		"beside another pay begun since": {true, true, browser.CodeOutcomeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			runner := &countRunner{}
			e.s.Pay = runner
			g := e.connect()
			start := time.Now().Truncate(time.Second)
			e.askedToPay(g, l, start)
			yes := start.Add(16 * time.Minute)
			var rec checkoutRecord
			read := func() int64 {
				it, err := getDoc(ctx, e.kv, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
				if err != nil {
					t.Fatal(err)
				}
				return it.Ver
			}
			ver := read()
			e.nowIs(yes)
			if c.describe {
				if out, sc := e.describePay(g, l.op, l.again, map[string]any{"url": l.args["url"], "ref": l.args["ref"]}); sc["browser_block"] == nil {
					t.Fatalf("described again: %s", out)
				}
				ver = read()
			}
			if c.beside {
				const cart = fakes.ShopCheckout + "?cart=2"
				if err := putDoc(ctx, e.kv, store.Item{PK: tenantPK(tenant), SK: skCheckout(g.ID, cart), Ver: 1}, rec, store.Cond{}); err != nil {
					t.Fatal(err)
				}
				if out, ok := e.s.armPay(ctx, g, cart, rec, 1, nil, "op_other"); !ok {
					t.Fatalf("the other pay isn't armed: %v", out)
				}
			}
			card := issuedCard{Card: "ic_1", Tenant: tenant, Case: "pc_1", Version: 1, Ends: yes.Add(time.Hour), Made: yes}
			if err := putDoc(ctx, e.kv, store.Item{PK: pkIssuing, SK: skCaseCard(tenant, "pc_1", 1)}, card, store.Cond{}); err != nil {
				t.Fatal(err)
			}
			args := browserArgs{URL: fakes.ShopCheckout, Purchase: &purchaseArg{CardID: "ic_1", Checkout: rec.Checkout,
				Lease: payjob.Lease{Tenant: tenant, Case: "pc_1", Version: 1, Holder: l.op, Amount: 250, Currency: "EUR", Host: "shop.example"}}}
			p := permit.Permit{Op: l.op + payOpSuffix, Approval: "exc_late", PinsSigned: true, Pins: map[string]any{PinApprovedMinor: "250", PinApprovedCurrency: "EUR"}}
			op, out := e.s.browsePay(ctx, g, p, args, rec, ver)
			_, sc := textOf(out)
			if c.code != "" {
				if op != OpNotSent || code(sc) != c.code || len(runner.ids) != 0 {
					t.Fatalf("the pay: op %s, handed over %v, %v", op, runner.ids, out)
				}
				return
			}
			if op != OpUnknown || len(runner.ids) != 1 {
				t.Fatalf("the pay: op %s, handed over %v, %v", op, runner.ids, out)
			}
			if op, out := e.s.browsePay(ctx, g, p, args, rec, read()); op != OpNotSent || len(runner.ids) != 1 {
				t.Fatalf("the same pay again: op %s, handed over %v, %v", op, runner.ids, out)
			}
		})
	}
}

// A late yes whose page can't be read says which of the ways it was: only a
// page that was read and differs is a changed one, which ends the yes. After
// any other but a site that turned us away, the same yes is tried again, and
// the whole of it compared again.
// Category: money
// Attack: a page that wasn't read told as one that changed, or a second try that pays with no compare
// Refused: each by its own word, with no block and no order
func TestALateYesWhosePageWasntReadSaysSo(t *testing.T) {
	l := sharedLateYes(t)
	pages := func(e *browserEnv, change func(*browser.Page)) {
		p := e.b.PageOf(fakes.ShopCheckout)
		change(&p)
		e.b.Pages = map[string]browser.Page{fakes.ShopCheckout: p}
	}
	for name, c := range map[string]struct {
		change func(*browserEnv)
		code   string
		stands bool // a second try is told the same
	}{
		"every browser is at work": {func(e *browserEnv) { e.b.Busy = true }, browser.CodeBrowserBusy, false},
		"the browser is down":      {func(e *browserEnv) { e.b.Down = true }, browser.CodeBrowserDown, false},
		"no checkout on the page":  {func(e *browserEnv) { pages(e, func(p *browser.Page) { p.Checkout = nil }) }, browser.CodeTotalUnread, false},
		"the site turns us away":   {func(e *browserEnv) { pages(e, func(p *browser.Page) { p.Refused = "access_denied" }) }, browser.CodeSiteRefused, true},
	} {
		for _, total := range []string{"2.50", "2.51"} {
			t.Run(name+", then "+total, func(t *testing.T) {
				e := newBrowserEnv(t)
				g := e.connect()
				start := time.Now().Truncate(time.Second)
				e.askedToPay(g, l, start)
				yes := start.Add(16 * time.Minute)
				e.nowIs(yes)
				again := func(op string) (string, map[string]any) {
					return e.describePay(g, l.op, op, map[string]any{"url": l.args["url"], "ref": l.args["ref"]})
				}
				c.change(e)
				if out, sc := again(l.again); code(sc) != c.code || sc["browser_block"] != nil || len(e.b.Orders) != 0 {
					t.Fatalf("described: %s", out)
				}
				e.b.Busy, e.b.Down, e.b.Pages, e.b.Total = false, false, nil, total
				yes = yes.Add(10 * time.Minute)
				e.nowIs(yes)
				out, sc := again(l.op + ":describe:3") // KIFF numbers each try
				block, _ := sc["browser_block"].(map[string]any)
				if c.stands {
					if code(sc) != c.code || block != nil {
						t.Fatalf("a second try at a site that turned us away: %s", out)
					}
					return
				}
				if total != "2.50" {
					if code(sc) != browser.CodeCheckoutChanged || block != nil {
						t.Fatalf("a second try with another total: %s", out)
					}
					return
				}
				if block == nil {
					t.Fatalf("a second try: %s", out)
				}
				if out, sc := e.payNow(g, l, block, yes); code(sc) != "" || len(e.b.Orders) != 1 {
					t.Fatalf("the pay: %s (orders %v)", out, e.b.Orders)
				}
			})
		}
	}
}

// The taf may have read the checkout itself since: that read counts as a fresh
// one, with no other, and only where it's the same.
func TestALateYesTakesTheTafsOwnFreshRead(t *testing.T) {
	l := sharedLateYes(t)
	for total, want := range map[string]string{"2.50": "", "2.51": browser.CodeCheckoutChanged} {
		e := newBrowserEnv(t)
		g := e.connect()
		start := time.Now().Truncate(time.Second)
		e.askedToPay(g, l, start)
		yes := start.Add(time.Hour)
		e.nowIs(yes)
		e.b.Total = total
		if _, sc := e.callOn(g, "", "", yes, "browse_checkout", map[string]any{"url": l.args["url"]}); sc["total"] != total {
			t.Fatalf("read: %v", sc)
		}
		sessions := e.b.Sessions
		out, sc := e.describePay(g, l.op, l.again, map[string]any{"url": l.args["url"], "ref": l.args["ref"]})
		if code(sc) != want || (sc["browser_block"] != nil) != (want == "") || e.b.Sessions != sessions {
			t.Errorf("%s: %s, %d more sessions", total, out, e.b.Sessions-sessions)
		}
	}
}

// Nothing is described again for a pay nobody was asked about, past the
// longest a question waits, for another control, or once a pay on the same
// checkout may have placed the order.
func TestALateYesWithNothingAskedDescribesNothing(t *testing.T) {
	l := sharedLateYes(t)
	for name, c := range map[string]struct {
		late   time.Duration
		op     lateYes
		before func(*browserEnv, *Grant, time.Time)
		code   string
	}{
		"another pay":      {time.Hour, lateYes{op: "op_other", again: "op_other:describe:2", args: l.args}, nil, browser.CodeTotalUnread},
		"after eight days": {8 * 24 * time.Hour, l, nil, browser.CodeTotalUnread},
		"another control":  {time.Hour, lateYes{op: l.op, again: l.again, args: map[string]any{"url": l.args["url"], "ref": "apply"}}, nil, browser.CodeCheckoutChanged},
		"an order that may exist": {time.Hour, l, func(e *browserEnv, g *Grant, at time.Time) {
			var rec checkoutRecord
			it, err := getDoc(context.Background(), e.kv, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := e.s.armPay(context.Background(), g, fakes.ShopCheckout, rec, it.Ver, nil, "op_test"); !ok {
				t.Fatal("not armed")
			}
		}, browser.CodeOutcomeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			start := time.Now().Truncate(time.Second)
			e.askedToPay(g, l, start)
			if c.before != nil {
				c.before(e, g, start)
			}
			e.nowIs(start.Add(c.late))
			out, sc := e.describePay(g, c.op.op, c.op.again, map[string]any{"url": c.op.args["url"], "ref": c.op.args["ref"]})
			if code(sc) != c.code || sc["browser_block"] != nil || len(e.b.Orders) != 0 {
				t.Fatalf("described: %s", out)
			}
		})
	}
}

// Two questions can wait for the same things at one shop. Once one of them was
// paid and nobody knows how it ended, a yes to the other buys nothing, however
// late it comes, whatever was read since and whatever address the shop gives
// the cart: the checkout's own mark lasts a day, on its address alone. Nor does
// it once the first one is known to have ordered, since neither question told
// its person of the other.
// Category: money
// Attack: a second pay for what a first may have bought, approved days later or on a new checkout
// Refused: outcome_unknown, or already_bought, no block, no order
func TestALateYesNeverPaysBesideAPayThatMayHaveOrdered(t *testing.T) {
	first := sharedLateYes(t)
	at := func(op, url string) lateYes {
		return lateYes{op: op, asked: op + ":describe", again: op + ":describe:2", args: map[string]any{"url": url, "ref": first.args["ref"]}}
	}
	same, anew := at("op_second", fakes.ShopCheckout), at("op_second", fakes.ShopCheckout+"?checkout_session_id=cs_2")
	for name, c := range map[string]struct {
		second lateYes
		lose   bool
		read   bool
		item   string // what the second question's cart holds instead
		then   string // and what it holds by the yes, where that's something else
		late   time.Duration
		code   string
	}{
		"an hour later":                                 {second: same, lose: true, late: time.Hour, code: browser.CodeOutcomeUnknown},
		"25 hours later":                                {second: same, lose: true, late: 25 * time.Hour, code: browser.CodeOutcomeUnknown},
		"six days later, read again since":              {second: same, lose: true, read: true, late: 6 * 24 * time.Hour, code: browser.CodeOutcomeUnknown},
		"a new checkout, an hour later":                 {second: anew, lose: true, late: time.Hour, code: browser.CodeOutcomeUnknown},
		"a new checkout, 25 hours later":                {second: anew, lose: true, late: 25 * time.Hour, code: browser.CodeOutcomeUnknown},
		"a new checkout, read again since":              {second: anew, lose: true, read: true, late: 6 * 24 * time.Hour, code: browser.CodeOutcomeUnknown},
		"other things on the same address":              {second: same, lose: true, item: "Red pen", late: 25 * time.Hour},
		"a new checkout with other things":              {second: anew, lose: true, item: "Red pen", late: 25 * time.Hour},
		"the first one's outcome was known":             {second: same, late: 48 * time.Hour, code: browser.CodeAlreadyBought},
		"a new checkout, the first one's outcome known": {second: anew, late: 48 * time.Hour, code: browser.CodeAlreadyBought},
		"other things, the first one's outcome known":   {second: same, item: "Red pen", late: 48 * time.Hour},
		"other things by then, its outcome known":       {second: same, then: "Red pen", late: 48 * time.Hour, code: browser.CodeAlreadyBought},
		"other things by then, its outcome unknown":     {second: same, lose: true, then: "Red pen", late: 48 * time.Hour, code: browser.CodeOutcomeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			start := time.Now().Truncate(time.Second)
			e.b.LineItem = c.item
			e.askedToPay(g, c.second, start)
			e.b.LineItem = ""
			block := e.asked(g, first, start)
			e.b.LoseAnswer = c.lose
			e.payNow(g, first, block, start)
			e.b.LoseAnswer = false
			orders := len(e.b.Orders)
			if orders != 1 {
				t.Fatalf("the first pay: %v", e.b.Orders)
			}
			yes := start.Add(c.late)
			e.nowIs(yes)
			e.b.LineItem = cmp.Or(c.then, c.item)
			if c.read {
				if _, sc := e.callOn(g, "", "", yes, "browse_checkout", map[string]any{"url": c.second.args["url"]}); sc["total"] != "2.50" {
					t.Fatalf("read: %v", sc)
				}
			}
			out, sc := e.describePay(g, c.second.op, c.second.again, maps.Clone(c.second.args))
			if code(sc) != c.code || (sc["browser_block"] != nil) != (c.code == "") || len(e.b.Orders) != orders {
				t.Fatalf("described again: %s", out)
			}
			if c.code != "" && !strings.Contains(out, start.UTC().Format(time.RFC3339)) {
				t.Fatalf("it doesn't say when the other was made: %s", out)
			}
		})
	}
}

// A yes inside the read's 15 minutes isn't described again, so the pay itself
// looks for another's mark, right before its click. A new ask for the same
// things waits a day, on a new checkout too, since a Card may let it go with
// nobody asked; then it goes on the new yes, and the old one still doesn't.
// Category: money
// Attack: two questions for the same cart on two checkouts, both approved within minutes
// Refused: outcome_unknown, nothing clicked
func TestAPayLooksForAnotherRightBeforeItsClick(t *testing.T) {
	first := sharedLateYes(t)
	args := map[string]any{"url": fakes.ShopCheckout + "?checkout_session_id=cs_2", "ref": first.args["ref"]}
	second := lateYes{op: "op_second", asked: "op_second:describe", args: args}
	third := lateYes{op: "op_third", asked: "op_third:describe", args: args}
	e := newBrowserEnv(t)
	g := e.connect()
	start := time.Now().Truncate(time.Second)
	block2 := e.asked(g, second, start)
	block1 := e.asked(g, first, start)
	e.nowIs(start.Add(time.Minute))
	e.b.LoseAnswer = true
	if out, _ := e.payNow(g, first, block1, start.Add(time.Minute)); len(e.b.Orders) != 1 {
		t.Fatalf("the first pay: %s (orders %v)", out, e.b.Orders)
	}
	e.b.LoseAnswer = false
	soon := start.Add(5 * time.Minute)
	e.nowIs(soon)
	if out, sc := e.payNow(g, second, block2, soon); code(sc) != browser.CodeOutcomeUnknown || len(e.b.Orders) != 1 {
		t.Fatalf("the second, five minutes on: %s (orders %v)", out, e.b.Orders)
	}
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skPayMark(g.ID, second.op)); ok {
		t.Fatal("a pay that clicked nothing left its mark")
	}
	// The same things at another price are still the same things.
	page := e.b.PageOf(args["url"].(string))
	dearer := *page.Checkout
	dearer.Lines = slices.Clone(dearer.Lines)
	dearer.Lines[0].Price = "1.30"
	page.Checkout = &dearer
	e.b.Pages = map[string]browser.Page{page.URL: page}
	if _, sc := e.callOn(g, "", "", soon, "browse_checkout", map[string]any{"url": args["url"]}); sc["total"] != "2.50" {
		t.Fatalf("read: %v", sc)
	}
	if out, sc := e.describePay(g, third.op, third.asked, maps.Clone(args)); code(sc) != browser.CodeOutcomeUnknown || sc["browser_block"] != nil {
		t.Fatalf("asked for again within the day: %s", out)
	}
	e.b.Pages = nil
	later := start.Add(25 * time.Hour)
	e.nowIs(later)
	third.op, third.asked = "op_fourth", "op_fourth:describe"
	if out, sc := e.describePay(g, second.op, second.op+":describe:2", maps.Clone(args)); code(sc) != browser.CodeOutcomeUnknown {
		t.Fatalf("the old yes: %s", out)
	}
	if out, sc := e.payNow(g, third, e.asked(g, third, later), later); code(sc) != "" || len(e.b.Orders) != 2 {
		t.Fatalf("asked afresh: %s (orders %v)", out, e.b.Orders)
	}
}

// A pay's mark holds no words of what was bought, and goes with the connection.
func TestAPaysMarkHoldsNoWordsAndGoesWithItsGrant(t *testing.T) {
	l := sharedLateYes(t)
	e := newBrowserEnv(t)
	g := e.connect()
	start := time.Now().Truncate(time.Second)
	block := e.asked(g, l, start)
	e.b.LoseAnswer = true
	e.payNow(g, l, block, start)
	it, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skPayMark(g.ID, l.op))
	var kept map[string]string
	if err := json.Unmarshal(it.Doc, &kept); !ok || err != nil || len(kept) != 6 || len(kept["shop"]) != 64 || kept["shop"] == kept["buys"] || kept["shop"] == kept["on"] || len(kept["salt"]) != 32 || len(kept["on"]) != 64 || len(kept["buys"]) != 64 || len(kept["op"]) != 64 || kept["on"] == kept["buys"] {
		t.Fatalf("kept: %v %s", ok, it.Doc)
	}
	if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 {
		t.Fatalf("disconnect: %d %v", st, out)
	}
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skPayMark(g.ID, l.op)); ok {
		t.Fatal("still kept once disconnected")
	}
}

// What's kept of a question holds nothing of the page, and goes with the
// connection.
func TestWhatAPayWasAskedOnHoldsNoWordsAndGoesWithItsGrant(t *testing.T) {
	l := sharedLateYes(t)
	e := newBrowserEnv(t)
	g := e.connect()
	e.b.Delivery = &browser.Address{Name: "Ana", Line1: "12 rue des Lilas", PostalCode: "75011", City: "Paris", Country: "FR"}
	e.askedToPay(g, l, time.Now().Truncate(time.Second))
	it, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skAsked(g, l.op))
	var kept map[string]string
	if err := json.Unmarshal(it.Doc, &kept); !ok || err != nil || len(kept) != 3 || kept["at"] == "" || len(kept["salt"]) != 32 || len(kept["asks"]) != 64 {
		t.Fatalf("kept: %v %s", ok, it.Doc)
	}
	e.nowIs(time.Now())
	if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 {
		t.Fatalf("disconnect: %d %v", st, out)
	}
	if _, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skAsked(g, l.op)); ok {
		t.Fatal("still kept once disconnected")
	}
}

// Only the person's own word, signed by KIFF for that very pay, lifts what an
// unknown pay holds. Then the same things are asked for again on the page as
// it is, and paid once.
// Category: money
// Attack: a word that isn't theirs, isn't known, or is of another pay or another connection, taken for "it wasn't ordered"
// Refused: outcome_unknown, and nothing is paid beside a pay that may have ordered
func TestOnlyItsPersonsWordLiftsAnUnknownPay(t *testing.T) {
	first := sharedLateYes(t)
	args := map[string]any{"url": fakes.ShopCheckout + "?checkout_session_id=cs_2", "ref": first.args["ref"]}
	second := lateYes{op: "op_second", asked: "op_second:describe", again: "op_second:describe:2", args: args}
	said := func(op, outcome string) any { return []map[string]string{{"op": op, "outcome": outcome}} }
	for name, c := range map[string]struct {
		settled any
		late    time.Duration
		code    string
	}{
		"nobody said":                 {nil, time.Hour, browser.CodeOutcomeUnknown},
		"it wasn't ordered":           {said(first.op, "not_ordered"), time.Hour, ""},
		"it was ordered":              {said(first.op, "ordered"), time.Hour, browser.CodeOutcomeUnknown},
		"a word not known here":       {said(first.op, "cancelled"), time.Hour, browser.CodeOutcomeUnknown},
		"another pay wasn't ordered":  {said("op_other", "not_ordered"), time.Hour, browser.CodeOutcomeUnknown},
		"no pay named":                {said("", "not_ordered"), time.Hour, browser.CodeOutcomeUnknown},
		"it's the second one named":   {[]map[string]string{{"op": "op_other", "outcome": "not_ordered"}, {"op": first.op, "outcome": "not_ordered"}}, time.Hour, ""},
		"while it may still be at it": {said(first.op, "not_ordered"), 4 * time.Minute, browser.CodeBrowserBusy},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			start := time.Now().Truncate(time.Second)
			e.askedToPay(g, second, start)
			block := e.asked(g, first, start)
			e.b.LoseAnswer = true
			e.payNow(g, first, block, start)
			e.b.LoseAnswer = false
			if len(e.b.Orders) != 1 {
				t.Fatalf("the first pay: %v", e.b.Orders)
			}
			yes := start.Add(c.late)
			e.nowIs(yes)
			out, sc := e.describeSettled(g, second.op, second.again, maps.Clone(args), c.settled)
			again, _ := sc["browser_block"].(map[string]any)
			_, held, _ := e.kv.Get(context.Background(), tenantPK(tenant), skPayMark(g.ID, first.op))
			if code(sc) != c.code || (again != nil) != (c.code == "") || held != (c.code != "") || len(e.b.Orders) != 1 {
				t.Fatalf("described again, the mark kept %v: %s", held, out)
			}
			if c.code == browser.CodeBrowserBusy && sc["retry_after"] != float64(60) {
				t.Fatalf("it doesn't say when to come back: %s", out)
			}
			if again == nil {
				return
			}
			if out, sc := e.payNow(g, second, again, yes); code(sc) != "" || len(e.b.Orders) != 2 {
				t.Fatalf("paid: %s (orders %v)", out, e.b.Orders)
			}
			// The checkout it was made on is free too, for a yes of its own.
			var rec checkoutRecord
			if _, err := getDoc(context.Background(), e.kv, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec); err != nil && !errors.Is(err, errNotFound) || !rec.UnknownAt.IsZero() || rec.ArmedFor != "" {
				t.Fatalf("the first checkout still holds: %v %+v", err, rec)
			}
		})
	}
}

// Of two pays whose outcome nobody knows, a word on one leaves the other's
// hold where it is.
// Category: money
// Attack: "that one wasn't ordered" taken for every pay of the same things
// Refused: outcome_unknown, until its person has said of each
func TestAWordOnOnePayLiftsNoOther(t *testing.T) {
	first := sharedLateYes(t)
	at := func(op, cart string) lateYes {
		return lateYes{op: op, asked: op + ":describe", again: op + ":describe:2", args: map[string]any{"url": fakes.ShopCheckout + "?checkout_session_id=" + cart, "ref": first.args["ref"]}}
	}
	other, last := at("op_other", "cs_2"), at("op_last", "cs_3")
	e := newBrowserEnv(t)
	g := e.connect()
	start := time.Now().Truncate(time.Second)
	e.askedToPay(g, last, start)
	b1, b2 := e.asked(g, first, start), e.asked(g, other, start)
	// Both clicked at once: neither saw the other's mark.
	e.b.LoseAnswer = true
	e.payNow(g, first, b1, start)
	it, ok, _ := e.kv.Get(context.Background(), tenantPK(tenant), skPayMark(g.ID, first.op))
	if !ok {
		t.Fatal("the first pay left no mark")
	}
	if _, _, err := e.kv.Delete(context.Background(), it.PK, it.SK); err != nil {
		t.Fatal(err)
	}
	e.payNow(g, other, b2, start)
	it.Ver = 1
	if err := e.kv.Put(context.Background(), it, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.b.LoseAnswer = false
	if len(e.b.Orders) != 2 {
		t.Fatalf("the two pays: %v", e.b.Orders)
	}
	e.nowIs(start.Add(time.Hour))
	if out, sc := e.describeSettled(g, last.op, last.again, maps.Clone(last.args), []map[string]string{{"op": first.op, "outcome": "not_ordered"}}); code(sc) != browser.CodeOutcomeUnknown {
		t.Fatalf("a word on one: %s", out)
	}
	if out, sc := e.describeSettled(g, last.op, last.op+":describe:3", maps.Clone(last.args), []map[string]string{{"op": first.op, "outcome": "not_ordered"}, {"op": other.op, "outcome": "not_ordered"}}); code(sc) != "" || sc["browser_block"] == nil {
		t.Fatalf("a word on each: %s", out)
	}
}

// KIFF names every pay its person said ordered nothing, whatever was bought. One that can't be lifted yet holds the same
// things, and says when to come back; something else is bought meanwhile.
// Category: money
// Attack: none; somebody who said "it didn't happen" of the pens, kept from buying paper
// Refused: the pens alone, browser_busy
func TestAPayNotLiftedYetHoldsNothingElse(t *testing.T) {
	first := sharedLateYes(t)
	e := newBrowserEnv(t)
	g := e.connect()
	start := time.Now().Truncate(time.Second)
	block := e.asked(g, first, start)
	e.b.LoseAnswer = true
	e.payNow(g, first, block, start)
	e.b.LoseAnswer = false
	at := start.Add(4 * time.Minute)
	e.nowIs(at)
	word := []map[string]string{{"op": first.op, "outcome": "not_ordered"}}
	ask := func(op, cart string) (string, map[string]any) {
		u := fakes.ShopCheckout + "?checkout_session_id=" + cart
		if out, sc := e.callOn(g, "", "", at, "browse_checkout", map[string]any{"url": u}); sc["total"] != "2.50" {
			t.Fatalf("read: %s", out)
		}
		return e.describeSettled(g, op, op+":describe", map[string]any{"url": u, "ref": first.args["ref"]}, word)
	}
	if out, sc := ask("op_pens", "cs_2"); code(sc) != browser.CodeBrowserBusy || sc["retry_after"] != float64(60) {
		t.Fatalf("the same things: %s", out)
	}
	// On the checkout the first one was made on, too.
	if out, sc := e.describeSettled(g, "op_again", "op_again:describe", maps.Clone(first.args), word); code(sc) != browser.CodeBrowserBusy {
		t.Fatalf("the same checkout: %s", out)
	}
	e.b.LineItem = "Paper"
	if out, sc := ask("op_paper", "cs_3"); code(sc) != "" || sc["browser_block"] == nil {
		t.Fatalf("something else: %s", out)
	}
}

// A case's card is ended before its hold goes, and the hold stays where it
// can't be: the card could still be charged.
// Category: money
// Attack: "it wasn't ordered" said while the first purchase's card still works, or its task still runs
// Refused: record_unavailable, or browser_busy with when to come back; the hold stands
func TestAnUnknownPaysCardEndsBeforeItsHoldGoes(t *testing.T) {
	ctx := context.Background()
	l := sharedLateYes(t)
	for name, c := range map[string]struct {
		ends   bool
		late   time.Duration
		code   string
		status string
		gone   bool
	}{
		"its card ended":          {true, time.Hour, "", "canceled", false},
		"its card can't be ended": {false, time.Hour, CodeRecordUnavailable, "active", false},
		"its task may still run":  {true, 12 * time.Minute, browser.CodeBrowserBusy, "active", false},
		"its card has no record":  {true, time.Hour, CodeRecordUnavailable, "active", true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			f := withCards(t, e.env)
			f.cards["ic_1"] = map[string]any{"id": "ic_1", "status": "active"}
			if !c.ends {
				f.cancelFails = 1
			}
			g := e.connect()
			start := time.Now().Truncate(time.Second)
			e.askedToPay(g, l, start)
			var rec checkoutRecord
			it, err := getDoc(ctx, e.kv, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec)
			if err != nil {
				t.Fatal(err)
			}
			card := issuedCard{Card: "ic_1", Tenant: tenant, Case: "pc_1", Version: 1, Ends: start.Add(2 * time.Hour), Made: start}
			if err := putDoc(ctx, e.kv, store.Item{PK: pkIssuing, SK: skCaseCard(tenant, "pc_1", 1), Ver: 1}, card, store.Cond{}); err != nil {
				t.Fatal(err)
			}
			lease := payjob.Lease{Tenant: tenant, Case: "pc_1", Version: 1, Holder: "op_first", Amount: 250, Currency: "EUR", Host: "shop.example"}
			if out, ok := e.s.armPay(ctx, g, fakes.ShopCheckout, rec, it.Ver, &lease, "op_first"); !ok {
				t.Fatalf("armed: %v", out)
			}
			if c.gone {
				if _, _, err := e.kv.Delete(ctx, pkIssuing, skCaseCard(tenant, "pc_1", 1)); err != nil {
					t.Fatal(err)
				}
			}
			e.nowIs(start.Add(c.late))
			kept, refused := e.s.settlePays(ctx, g, []string{"op_other", "op_first"})
			if refused != nil {
				t.Fatalf("every pay refused: %v", refused)
			}
			var sc map[string]any
			if out := kept.at(start); out != nil {
				_, sc = textOf(out)
			}
			_, held, _ := e.kv.Get(ctx, tenantPK(tenant), skPayMark(g.ID, leaseKey(lease)))
			if code(sc) != c.code || held != (c.code != "") || f.status("ic_1") != c.status {
				t.Fatalf("answered %v, the mark kept %v, the card %q", sc, held, f.status("ic_1"))
			}
		})
	}
}
