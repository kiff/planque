package planque

import (
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// Invariant: a taf reads, in its tools' words, that the pay enters the card made for the order, and what stays the person's
func TestThePaysWordsSayWhoEntersTheCard(t *testing.T) {
	said := map[string]string{}
	for _, tl := range browserMCPTools() {
		said[tl.Name] = tl.Description
	}
	for tool, wants := range map[string][]string{
		browsePay:      {payEntersCard, "never by you first"},
		browseAct:      {"browse_pay's, which enters the card itself where the Card pays with one made for the order", "a sign-in, a code, or a card the person keeps is the person's"},
		browseCheckout: {"who enters it (card)"},
	} {
		for _, want := range wants {
			if !strings.Contains(strings.ToLower(said[tool]), strings.ToLower(want)) {
				t.Errorf("%s doesn't say %q", tool, want)
			}
		}
	}
	for _, want := range []string{"a sign-in", "a code the bank or the shop sends", "a card the person keeps"} {
		if !strings.Contains(strings.ToLower(payEntersCard), want) {
			t.Errorf("the pay's words don't leave the person %q", want)
		}
	}
}

// Invariant: a checkout's answer says who enters the card only where this grant's pay can enter one, and its page asks for a card
func TestACheckoutSaysWhoEntersItsCard(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(*browserEnv, *Grant)
		want bool
	}{
		{"a card field", func(*browserEnv, *Grant) {}, true},
		{"the shop's payment frame alone", func(e *browserEnv, _ *Grant) {
			page := e.b.PageOf(fakes.ShopCheckout)
			page.Fields, page.PaymentFrame = nil, true
			e.b.Pages = map[string]browser.Page{fakes.ShopCheckout: page}
		}, true},
		{"no card asked for", func(e *browserEnv, _ *Grant) {
			page := e.b.PageOf(fakes.ShopCheckout)
			page.Fields = nil
			e.b.Pages = map[string]browser.Page{fakes.ShopCheckout: page}
		}, false},
		{"no made card to enter", func(e *browserEnv, _ *Grant) { e.s.Pay = nil }, false},
		{"paying off", func(e *browserEnv, _ *Grant) { e.s.BrowserPay = false }, false},
		{"a shop it doesn't pay at", func(e *browserEnv, _ *Grant) { e.s.BrowserPaySites = []string{"other.example"} }, false},
		{"the owner's own Chrome", func(_ *browserEnv, g *Grant) { g.Request.Browser.Driver = DriverExtension }, false},
		{"a grant with no pay", func(e *browserEnv, g *Grant) {
			g.Tools = slices.DeleteFunc(g.Tools, func(t GrantedTool) bool { return t.Tool == browsePay })
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			e.s.Pay = &countRunner{}
			g := e.connectPaying("EUR", "shop.example")
			c.set(e, g)
			page := browser.Mask(e.b.PageOf(fakes.ShopCheckout), maxPageText)
			if got := e.s.cardOnPage(g, page); (got == payEntersCard) != c.want || (got == "") == c.want {
				t.Fatalf("%q", got)
			}
			if chromeGrant(g) || !slices.ContainsFunc(g.Tools, func(t GrantedTool) bool { return t.Tool == browsePay }) {
				return
			}
			out, sc := e.call(g, browseCheckout, map[string]any{"url": fakes.ShopCheckout})
			if (sc["card"] == payEntersCard) != c.want || code(sc) != "" {
				t.Fatalf("the answer: %s", out)
			}
			if strings.Contains(out, "4242 4242") {
				t.Fatal("a card's number is in the answer")
			}
		})
	}
}

// Invariant: the page tool still types no card, whatever the words say, and its refusal names who does
func TestThePageToolTypesNoCardAndSaysWhoDoes(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Pay = &countRunner{}
	g := e.connectPaying("EUR", "shop.example")
	out, sc := e.call(g, browseAct, map[string]any{"url": fakes.ShopCheckout, "read": e.b.ReadOf(fakes.ShopCheckout),
		"steps": []map[string]any{{"fill": "card", "value": "4000 0000 0000 0002"}}})
	if code(sc) != browser.CodePaymentStep || !strings.Contains(out, "a card made for the order is entered by the pay") {
		t.Fatalf("the refusal: %s", out)
	}
	if strings.Contains(e.b.StepsJSON(), "4000") || len(e.b.Orders) != 0 {
		t.Fatalf("a card was typed: %s, orders %v", e.b.StepsJSON(), e.b.Orders)
	}
	out, sc = e.call(g, browseAct, map[string]any{"url": fakes.ShopCheckout, "read": e.b.ReadOf(fakes.ShopCheckout),
		"steps": []map[string]any{{"click": "place"}}})
	if code(sc) != browser.CodePaymentStep || strings.Contains(out, "held for the owner") {
		t.Fatalf("a click that pays: %s", out)
	}
}
