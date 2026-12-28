package planque

import (
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
)

// Invariant: the practice shop takes an order from its pen's page to its checkout by the steps that a read's own words ask for: planque, its worker, Chromium and the shop run together
func TestAnOrderAtThePracticeShopReachesItsCheckout(t *testing.T) {
	needsChromium(t)
	shop := newRealShop(t, "")
	kept, pages := fakes.NewShopHandler()
	shop.pages = pages
	e := newBrowserEnv(t)
	e.s.Browser = shop.browser
	g := e.connect()

	var read map[string]any
	reads := func(tool string, args map[string]any) map[string]any {
		t.Helper()
		yes := ""
		if tool == browseAct {
			yes = "exc_order" // each step at a shop has its person's yes
		}
		out, sc := e.callOn(g, "", yes, time.Now(), tool, args)
		if code(sc) != "" || sc["page"] == nil {
			t.Fatalf("%s %v: %s", tool, args, out)
		}
		read = sc
		return sc["page"].(map[string]any)
	}
	// fills is an act on page as its read describes it: each fill into a field that it marks personal says submits.
	fills := func(page map[string]any, press string, fields ...string) map[string]any {
		t.Helper()
		var steps []map[string]any
		for i := 0; i+1 < len(fields); i += 2 {
			ref := refByLabel(page, "fields", fields[i])
			step := map[string]any{"fill": ref, "value": fields[i+1], "label": fields[i]}
			for _, f := range page["fields"].([]any) {
				if f := f.(map[string]any); f["ref"] == ref && f["personal"] == true {
					step["submits"] = true
				}
			}
			steps = append(steps, step)
		}
		send := refByLabel(page, "controls", press)
		click := map[string]any{"click": send, "label": press, "submits": true, "form": formOf(page, send)}
		for _, c := range page["controls"].([]any) {
			if c := c.(map[string]any); c["ref"] == send && c["may_place_an_order"] != nil {
				click["may_place_an_order"] = c["may_place_an_order"]
			}
		}
		return map[string]any{"url": page["url"], "read": read["read"], "steps": append(steps, click)}
	}
	link := func(page map[string]any, label string) string {
		t.Helper()
		for _, l := range page["links"].([]any) {
			if l := l.(map[string]any); l["label"] == label {
				return l["url"].(string)
			}
		}
		t.Fatalf("no link %q on %v", label, page["url"])
		return ""
	}

	page := reads(browseOpen, map[string]any{"url": "https://shop.example/item/pen"})
	cart := reads(browseAct, fills(page, "Add to cart", "Quantity", "12"))
	if text, _ := cart["text"].(string); !strings.Contains(text, "Total: 15.00 EUR") {
		t.Fatalf("the cart: %v", text)
	}
	form := reads(browseOpen, map[string]any{"url": link(cart, "Checkout")})
	review := reads(browseAct, fills(form, "Continue to payment", "Quantity", "12", "Address", "4 quai de la Seine", "Postal code", "75019", "City", "Paris"))
	at, _ := review["url"].(string)
	if !strings.HasPrefix(at, "https://shop.example/order/") {
		t.Fatalf("after the form it's on %s: %v", at, review["text"])
	}
	// The review's own way back shows what was typed.
	again := reads(browseOpen, map[string]any{"url": link(review, "Change the quantity or the address")})
	if ref := refByLabel(again, "fields", "Quantity"); ref == "" {
		t.Errorf("the way back shows no form: %v", again)
	}
	reads(browseOpen, map[string]any{"url": at})
	out, sc := e.call(g, browseCheckout, map[string]any{"url": at})
	if code(sc) != "" || sc["total"] != "15.00" || sc["currency"] != "EUR" {
		t.Fatalf("the checkout: %s", out)
	}
	if got := shop.arrived(); len(got) != 2 || !strings.HasPrefix(got[0], "qty=12") || !strings.HasPrefix(got[1], "qty=12&line1=4 quai de la Seine") {
		t.Errorf("the shop was sent %q", got)
	}
	if len(kept.Paid) != 0 {
		t.Errorf("%d paid, and nobody paid", len(kept.Paid))
	}
}
