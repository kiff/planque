package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// Invariant: a checkout's answer carries no card number and no credential in its address, whatever the worker that read it masked
// Category: privacy
// Attack: a worker on an older masking rule sends a line's name or the page's address with a card number or a token in it
// Refused: the answer shows the card's last four digits and the token as masked; the lines kept for the pay stay as read
func TestACheckoutAnswerIsMaskedByPlanqueItself(t *testing.T) {
	lines := []browser.Line{
		{Item: "Gift card 4242424242424242 12/29", Quantity: 1, Price: "25.00"},
		{Item: "Blue pen", Quantity: 2, Price: "1.25"},
	}
	merchant := &browser.Merchant{Name: "Shop 4242424242424242", Country: "FR"}
	delivery := &browser.Address{Name: "Ana", Line1: "12 rue des Lilas", Line2: "card 4242 4242 4242 4242", PostalCode: "69003", City: "Lyon", Country: "FR"}
	co := browser.Checkout{Lines: lines, Total: "27.50", Currency: "EUR", Merchant: merchant, Delivery: delivery}
	a := checkoutAnswer("shop.example", "https://shop.example/checkout?token=abc123def456&step=pay", co)
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	if strings.Contains(out, "4242424242424242") || strings.Contains(out, "abc123def456") {
		t.Fatalf("the answer shows what planque masks: %s", out)
	}
	got := a["lines"].([]browser.Line)
	if got[0].Item != "Gift card •••• 4242 12/29" || got[1].Item != "Blue pen" || got[0].Price != "25.00" || got[1].Quantity != 2 {
		t.Fatalf("lines: %+v", got)
	}
	if u, _ := a["url"].(string); !strings.HasPrefix(u, "https://shop.example/checkout?") || !strings.Contains(u, "step=pay") {
		t.Fatalf("url: %q", u)
	}
	if m, _ := a["merchant"].(*browser.Merchant); m == nil || m.Name != "Shop •••• 4242" || m.Country != "FR" {
		t.Fatalf("merchant: %+v", a["merchant"])
	}
	if d, _ := a["delivery"].(*browser.Address); d == nil || d.Line2 != "card •••• 4242" || d.Line1 != "12 rue des Lilas" || d.PostalCode != "69003" || d.City != "Lyon" {
		t.Fatalf("delivery: %+v", a["delivery"])
	}
	// The lines kept for the pay are the page's own, so a new read is compared with what it showed.
	if lines[0].Item != "Gift card 4242424242424242 12/29" || co.Lines[0].Item != lines[0].Item || merchant.Name != "Shop 4242424242424242" || delivery.Line2 != "card 4242 4242 4242 4242" {
		t.Fatalf("the kept lines changed: %+v", co.Lines)
	}
}

// Invariant: a text read in the owner's Chrome answers its title and address masked by planque, as its text is
// Category: privacy
// Attack: an extension on an older masking rule sends a title with a card number, or an address with a token
// Refused: the answer shows the card's last four digits and the token's value masked
func TestAChromeTextReadsTitleAndAddressAreMaskedByPlanque(t *testing.T) {
	c := newChromeRig(t)
	g := c.grant(t)
	c.answer = func(step map[string]any) (bool, map[string]any, string) {
		return true, shopPage("rd_1", map[string]any{"title": "Order 4242424242424242", "url": "https://shop.example/?token=abc123def456"}), ""
	}
	c.online(t)
	out, sc := c.call(g, browseRead, map[string]any{"url": "https://shop.example/"})
	if strings.Contains(out, "4242424242424242") || strings.Contains(out, "abc123def456") {
		t.Fatalf("the read shows what planque masks: %s", out)
	}
	if _, ok := sc["text"].(string); !ok {
		t.Fatalf("not the text read: %v", sc)
	}
	if sc["title"] != "Order •••• 4242" {
		t.Fatalf("title: %v", sc["title"])
	}
	if u, _ := sc["url"].(string); !strings.HasPrefix(u, "https://shop.example/?token=") {
		t.Fatalf("url: %q", u)
	}
}

// Invariant: a pay's answer shows the checkout's lines and the confirmation page masked by planque
// Category: privacy
// Attack: a line's name, or the confirmation page's title, carries a card number the worker didn't mask
// Refused: the answer shows the card's last four digits; the pay itself is the same
func TestAPaysAnswerIsMaskedByPlanque(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	e.b.LineItem = "Gift card 4242424242424242"
	if out, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" || strings.Contains(out, "4242424242424242") {
		t.Fatalf("checkout: %s", out)
	}
	out, sc := e.call(g, "browse_pay", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
	if code(sc) != "" || len(e.b.Orders) != 1 {
		t.Fatalf("pay: %s", out)
	}
	if strings.Contains(out, "4242424242424242") || !strings.Contains(out, "Gift card •••• 4242") {
		t.Fatalf("the pay's answer shows what planque masks: %s", out)
	}
}

// An address that isn't https is still named in an answer, without anything that could carry a credential; an https one keeps
// its path and query with credential values masked.
func TestAnAnsweredAddressIsNamedAndMasked(t *testing.T) {
	for raw, want := range map[string]string{
		"https://shop.example/thanks?order=1001&token=abc123def456":  "https://shop.example/thanks?order=1001&token=%5Bmasked%5D",
		"http://shop.example/thanks?order=1001&token=abc123def456#x": "http://shop.example/thanks",
		"http://user:pw@shop.example/confirm":                        "http://shop.example/confirm",
		"about:blank":                                                "about:blank",
		"data:text/html,Card 4242424242424242 token=abc123def456":    "data:",
		"about:secret-4242424242424242":                              "about:",
		"data:/text/html,Card 4242424242424242":                      "data:",
		"javascript://x/%0apay(4242424242424242)":                    "javascript:",
		"file:///home/u/4242424242424242":                            "file:",
		"http://shop.example/pay/4242424242424242":                   "http://shop.example/pay/•••• 4242",
		"https://shop.example/pay/4242424242424242?order=1001":       "https://shop.example/pay/•••• 4242?order=1001",
		"https://shop.example/orders/2026-12-03/1001":                "https://shop.example/orders/2026-12-03/1001",
		"javascript:pay('4242424242424242')":                         "javascript:",
	} {
		got := answerURL(raw)
		if strings.Contains(got, "abc123def456") || strings.Contains(got, "pw@") || strings.Contains(got, "42424242") {
			t.Errorf("%s: %q shows a credential", raw, got)
		}
		if got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
}
