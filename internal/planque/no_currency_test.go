package planque

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/stepkey"
)

// A checkout that shows a total and names no currency (a lone "$") can't be paid, and the taf is told so: a read that
// found no total says something else, since there another read may help.
func TestATotalWithNoNamedCurrencySaysSo(t *testing.T) {
	const says = "doesn't say in which currency"
	for name, c := range map[string]struct {
		total, currency string
		says            bool
	}{
		"a total, no currency":  {"12.00", "", true},
		"no total, no currency": {"", "", false},
		"no total":              {"", "EUR", false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			e.s.ChromeSigner = stepkey.Local{Key: mustKey(t)}
			g := e.connect()
			e.b.Pages = map[string]browser.Page{fakes.ShopCheckout: {URL: fakes.ShopCheckout, Title: "Checkout", Text: "Order total $12.00",
				Controls: []browser.Control{{Ref: "place", Label: "Place order"}}, Checkout: &browser.Checkout{Total: c.total, Currency: c.currency}}}
			out, sc := e.call(g, browseCheckout, map[string]any{"url": fakes.ShopCheckout})
			if code(sc) != "" || sc["checkout"] != nil || strings.Contains(out, says) != c.says {
				t.Errorf("read: %s", out)
			}
			if sc["total"] != nil || sc["currency"] != nil {
				t.Errorf("a total with no currency is given as one: %s", out)
			}
			if out, sc = e.describePay(g, "op_1", "op_1:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != browser.CodeTotalUnread || sc["browser_block"] != nil {
				t.Errorf("pay: %s", out)
			}
			// The page as a pay opens it again.
			if _, _, res := e.s.openCheckout(context.Background(), g, permit.Permit{Op: "op_1", Expires: e.s.now().Add(time.Minute)}, fakes.ShopCheckout); res == nil {
				t.Error("a pay goes on")
			} else if out, sc = textOf(res); code(sc) != browser.CodeTotalUnread || strings.Contains(out, says) != c.says {
				t.Errorf("opened again: %s", out)
			}
		})
	}
}
