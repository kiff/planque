package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
)

// While paying is off in the hosted browser (PLANQUE_BROWSER_PAY not on, the
// default), a browser grant asked with every tool gets no browse_pay, one
// asked with browse_pay is refused, and a grant that holds it from before
// pays nothing: refused before any browser starts, whatever the approval.
// The hosted browser still opens, reads and reads a checkout.
func TestTheHostedBrowserPaysNothingWhilePayingIsOff(t *testing.T) {
	e := newBrowserEnv(t)
	// A grant connected while paying was on, with browse_pay.
	g := e.connect()
	e.s.BrowserPay = false

	st, out := e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}}})
	if st != 201 {
		t.Fatalf("every tool, paying off: %d %v", st, out)
	}
	if fresh, err := e.s.loadGrant(t.Context(), tenant, out["id"].(string)); err != nil {
		t.Fatal(err)
	} else {
		for _, tool := range fresh.Request.Tools {
			if tool.Tool == browsePay {
				t.Fatalf("browse_pay was offered with paying off: %+v", fresh.Request.Tools)
			}
		}
		if len(fresh.Request.Tools) == 0 {
			t.Fatal("no tool at all was offered")
		}
	}
	st, out = e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}, "currency": "EUR"},
		"tools": []map[string]any{{"tool": browseCheckout}, {"tool": browsePay}}})
	if st != 400 || !strings.Contains(mustJSONString(out), "paying in the hosted browser is off") {
		t.Fatalf("browse_pay asked for, paying off: %d %v", st, out)
	}

	if _, sc := e.call(g, browseCheckout, map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("a checkout read, paying off: %v", sc)
	}
	sessions := e.b.Sessions
	out2, sc := e.call(g, browsePay, map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
	if code(sc) != CodePayOff || sc["sent"] != false || len(e.b.Orders) != 0 || e.b.Sessions != sessions || !strings.Contains(out2, "nothing was paid") {
		t.Fatalf("a pay, paying off: %s %v", out2, sc)
	}
	// Turned on with no test shop listed, it still pays nowhere: paying on
	// means paying in test, at the shops listed for it.
	e.s.BrowserPay = true
	for _, sites := range [][]string{nil, {"other.example"}, {"myshop.example"}} {
		e.s.BrowserPaySites = sites
		out, sc := e.call(g, browsePay, map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
		if code(sc) != CodePayOff || sc["sent"] != false || len(e.b.Orders) != 0 || e.b.Sessions != sessions || !strings.Contains(out, "test shops") {
			t.Fatalf("a pay at a shop not listed (%v): %s %v", sites, out, sc)
		}
	}
	// Listed, the same grant pays, once.
	e.s.BrowserPaySites = []string{"shop.example"}
	if _, sc := e.call(g, browsePay, map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != "" || len(e.b.Orders) != 1 {
		t.Fatalf("a pay, paying on: %v", sc)
	}
}

// The list reads host names only, and a malformed one stops planque.
func TestBrowserPaySitesFrom(t *testing.T) {
	if got, err := BrowserPaySitesFrom(" Shop.Example , fake-shop.example ,"); err != nil || len(got) != 2 || got[0] != "shop.example" || got[1] != "fake-shop.example" {
		t.Fatalf("the list: %v %v", got, err)
	}
	if got, err := BrowserPaySitesFrom(""); err != nil || got != nil {
		t.Fatalf("unset: %v %v", got, err)
	}
	for _, bad := range []string{"https://shop.example", "shop.example/checkout", "shop.example:443", "example", "co.uk", "fr"} {
		if _, err := BrowserPaySitesFrom(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}
