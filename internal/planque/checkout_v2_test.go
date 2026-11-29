package planque

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/stepkey"
)

// A total is counted exactly in its currency's minor units, or not at all.
func TestATotalIsCountedExactlyInMinorUnits(t *testing.T) {
	for in, want := range map[string]int64{"12.00": 1200, "12.5": 1250, "12": 1200, "0.07": 7, "0": 0} {
		if got, ok := minorOf(in, 2); !ok || got != want {
			t.Errorf("%q at 2: %d %v; want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"12.005", "-1.00", "1,200.00", "1e3", "12.", ".5", "", "١٢", "99999999999999999999"} {
		if got, ok := minorOf(in, 2); ok {
			t.Errorf("%q at 2: %d; want no amount", in, got)
		}
	}
	if got, ok := minorOf("1500", 0); !ok || got != 1500 {
		t.Errorf("JPY: %d %v", got, ok)
	}
	if _, ok := minorOf("15.5", 0); ok {
		t.Error("15.5 counted at scale 0")
	}
	// Yen is written without decimals (the worker writes each amount at its
	// currency's exponent): "1200.00" at scale 0 is no amount, here as in
	// KIFF's MinorUnits, so a block's total and total_minor agree on both sides.
	for _, in := range []string{"1200.00", "1200.0", "1200.50"} {
		if got, ok := minorOf(in, 0); ok {
			t.Errorf("%q at 0: %d; want no amount", in, got)
		}
	}
	for c, want := range map[string]int{"EUR": 2, "JPY": 0, "KWD": 3, "CLF": 4, "HUF": 2} {
		if got, ok := isoExponent(c); !ok || got != want {
			t.Errorf("%s: %d %v; want %d", c, got, ok, want)
		}
	}
	if _, ok := isoExponent("XAU"); ok {
		t.Error("XAU has an exponent")
	}
}

// What KIFF releases is what the click pays: the pay clicks only on a read
// described for its op, and only when the page's total is the amount KIFF's
// permit pins as approved. A read made since the describe, a pinned amount
// that isn't the page's, or a permit with no amount pays nothing.
func TestAPayClicksOnlyOnTheAmountKIFFReleased(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.ChromeSigner = stepkey.Local{Key: mustKey(t)}
	g := e.connect()
	read := func() {
		t.Helper()
		if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
			t.Fatalf("read: %v", sc)
		}
	}
	payWith := func(op string, describe bool, pins map[string]any) (string, map[string]any) {
		t.Helper()
		if describe {
			if _, sc := e.describePay(g, op, op+":describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); sc["browser_block"] == nil {
				t.Fatalf("describe: %v", sc)
			}
		}
		raw := mustJSON(map[string]any{"url": fakes.ShopCheckout, "ref": "place", IdempotencyArg: op})
		return textOf(e.s.call(context.Background(), g, browsePay, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browsePay,
			Sub: g.Request.Agent, Op: op, Args: raw, Approval: "exc_" + op, Pins: pins})))
	}
	approved := map[string]any{PinApprovedMinor: "250", PinApprovedCurrency: "EUR"}
	read()
	for name, c := range map[string]struct {
		describe bool
		pins     map[string]any
	}{
		"not described":           {false, approved},
		"another amount approved": {true, map[string]any{PinApprovedMinor: "200", PinApprovedCurrency: "EUR"}},
		"another currency":        {true, map[string]any{PinApprovedMinor: "250", PinApprovedCurrency: "USD"}},
		"a decimal pin":           {true, map[string]any{PinApprovedMinor: "2.50", PinApprovedCurrency: "EUR"}},
		"no amount":               {true, nil},
	} {
		if out, sc := payWith("op_"+strings.ReplaceAll(name, " ", "_"), c.describe, c.pins); code(sc) != browser.CodeCheckoutChanged || len(e.b.Orders) != 0 {
			t.Errorf("%s: %s", name, out)
		}
	}
	// Described, then read again: the record is replaced, and the describe with it.
	if _, sc := e.describePay(g, "op_reread", "op_reread:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); sc["browser_block"] == nil {
		t.Fatalf("describe: %v", sc)
	}
	read()
	if out, sc := payWith("op_reread", false, approved); code(sc) != browser.CodeCheckoutChanged || len(e.b.Orders) != 0 || !strings.Contains(out, "wasn't described") {
		t.Errorf("read again after the describe: %s", out)
	}
	// The price moves after the owner approved 2.50: KIFF re-describes at 3.00
	// but releases what was approved, and the click pays nothing.
	e.b.Total = "3.00"
	read()
	if out, sc := payWith("op_moved", true, approved); code(sc) != browser.CodeCheckoutChanged || len(e.b.Orders) != 0 {
		t.Errorf("the price moved: %s", out)
	}
	// The amount released is the page's: paid once, on an account that
	// enforces pins too (the amount pins are no argument's).
	e.s.EnforcePins = map[string]bool{"*": true}
	if out, sc := payWith("op_paid", true, map[string]any{PinApprovedMinor: "300", PinApprovedCurrency: "EUR"}); code(sc) != "" || len(e.b.Orders) != 1 {
		t.Fatalf("the pay: %s", out)
	}
}

// A yen checkout as the worker sends it ("JPY 1,200" read as "1200") is
// described at scale 0, signed as total "1200", total_minor 1200, and paid
// on KIFF's whole-yen pin; "1200.50" yen is no amount, and a pin with a
// decimal point releases nothing.
func TestAZeroDecimalCurrencyIsCountedAsTheWorkerWritesIt(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.ChromeSigner = stepkey.Local{Key: mustKey(t)}
	g := e.connectPaying("JPY", "shop.example")
	e.b.Total, e.b.Currency = "1200.50", "JPY"
	read := func() {
		t.Helper()
		if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
			t.Fatalf("read: %v", sc)
		}
	}
	read()
	if out, sc := e.describePay(g, "op_half", "op_half:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); sc["browser_block"] != nil || code(sc) != browser.CodeTotalUnread {
		t.Fatalf("1200.50 JPY described: %s", out)
	}
	e.b.Total = "1200"
	read()
	payWith := func(op string, minor string) (string, map[string]any) {
		t.Helper()
		out, sc := e.describePay(g, op, op+":describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
		bb, _ := sc["browser_block"].(map[string]any)
		if bb == nil {
			t.Fatalf("1200.00 JPY not described: %s", out)
		}
		block, _ := bb["block"].(map[string]any)
		if block["total"] != "1200" || block["total_minor"] != float64(1200) || block["scale"] != float64(0) || block["currency"] != "JPY" {
			t.Fatalf("block: total %v total_minor %v scale %v currency %v", block["total"], block["total_minor"], block["scale"], block["currency"])
		}
		raw := mustJSON(map[string]any{"url": fakes.ShopCheckout, "ref": "place", IdempotencyArg: op})
		return textOf(e.s.call(context.Background(), g, browsePay, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browsePay,
			Sub: g.Request.Agent, Op: op, Args: raw, Approval: "exc_" + op, Pins: map[string]any{PinApprovedMinor: minor, PinApprovedCurrency: "JPY"}})))
	}
	if out, sc := payWith("op_decimal_pin", "1200.50"); code(sc) != browser.CodeCheckoutChanged || len(e.b.Orders) != 0 {
		t.Errorf("a decimal pin released the pay: %s", out)
	}
	if out, sc := payWith("op_yen", "1200"); code(sc) != "" || len(e.b.Orders) != 1 {
		t.Fatalf("1200 JPY not paid: %s", out)
	}
}

// A total that doesn't count exactly in its currency's minor units is never
// described: no block, so KIFF has no amount to decide.
func TestATotalThatDoesntCountIsNotDescribed(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.ChromeSigner = stepkey.Local{Key: mustKey(t)}
	g := e.connect()
	e.b.Total = "2.505"
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("read: %v", sc)
	}
	out, sc := e.describePay(g, "op_x", "op_x:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
	if sc["browser_block"] != nil || code(sc) != browser.CodeTotalUnread {
		t.Fatalf("described %s", out)
	}
	var rec checkoutRecord
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skCheckout(g.ID, fakes.ShopCheckout), &rec); err != nil || len(rec.Described) != 0 {
		t.Fatalf("recorded %v %v", rec.Described, err)
	}
}

// KIFF describes a held pay again once its block expired, under a counted
// describe permit: "<op>:describe" and "<op>:describe:<n>" (n 2 to 9999, no
// leading zero) describe the pay op, and nothing else does.
// The shared vector's describe_ops say the same to KIFF.
func TestALaterDescribeIsTheSamePaysOwn(t *testing.T) {
	ok, no := describeOps("op_1")
	for _, o := range ok {
		if !describePermitFor(o, "op_1") {
			t.Errorf("%s refused", o)
		}
	}
	for _, o := range no {
		if describePermitFor(o, "op_1") {
			t.Errorf("%s taken", o)
		}
	}
	// A later describe answers a fresh block on the same read, recorded under the pay's op.
	e := newBrowserEnv(t)
	e.s.ChromeSigner = stepkey.Local{Key: mustKey(t)}
	g := e.connect()
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("read: %v", sc)
	}
	_, first := e.describePay(g, "op_late", "op_late:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
	_, again := e.describePay(g, "op_late", "op_late:describe:2", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
	b1, _ := first["browser_block"].(map[string]any)
	b2, _ := again["browser_block"].(map[string]any)
	if b1 == nil || b2 == nil {
		t.Fatalf("describes: %v / %v", first, again)
	}
	n1, _ := b1["block"].(map[string]any)["nonce"].(string)
	n2, _ := b2["block"].(map[string]any)["nonce"].(string)
	if n1 == "" || n1 == n2 {
		t.Errorf("the later describe's nonce: %q then %q", n1, n2)
	}
}

// describeOps are the describe permits for op that planque takes, and ones it
// refuses, as the shared vector carries them: KIFF's counter runs from 2 to
// 9999, and its ends are taken, the numbers past them refused.
func describeOps(op string) (ok, no []string) {
	ok = []string{op + ":describe", op + ":describe:2", op + ":describe:10", op + ":describe:9999"}
	no = []string{op, op + ":describe:", op + ":describe:1", op + ":describe:0", op + ":describe:02", op + ":describe:10000",
		op + ":describe:x", op + ":describe:2:3", op + ":describe:-2", op + ":describe:dn7n542x4ow0", op + ":describe 2",
		op + ":open", op + "x:describe", "other_op:describe", ":describe"}
	return ok, no
}
