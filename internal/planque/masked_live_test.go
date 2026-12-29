package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// A shop's checkout often holds its session in its own address. The taf is told that address with the session hidden,
// and reads the same checkout again by what it was told, from the real browser, which hides it before planque does.
// Category: a key in an address
// Attack: every answer read for the session, and another connection naming the hidden address
// Refused: no answer holds it, and only the connection it was told to opens it
func TestBrowserLiveReopensACheckoutByItsHiddenAddress(t *testing.T) {
	const secret = fakes.ShopSession
	told := liveCheckout + "?checkout_session_id=%5Bmasked%5D"
	// Whichever tool opened it first, since each one's answer may say it.
	for _, first := range []string{"browse_open", "browse_read", "browse_checkout"} {
		e, _ := newLiveBrowserEnv(t)
		g := e.connect()
		if _, sc := e.call(g, "browse_open", map[string]any{"url": told}); code(sc) != CodeMaskedAddress {
			t.Fatalf("before this connection was told it: %v", sc)
		}
		out, sc := e.call(g, first, map[string]any{"url": liveCheckout + "/start"})
		if code(sc) != "" || strings.Contains(out, secret) {
			t.Fatalf("%s: %s", first, out)
		}
		for _, tool := range []string{"browse_open", "browse_read", "browse_checkout"} {
			out, sc := e.call(g, tool, map[string]any{"url": told})
			if code(sc) != "" || strings.Contains(out, secret) {
				t.Errorf("%s, then %s by the address as it was told: %s", first, tool, out)
			}
		}
	}
}

// The browser says the real address beside each one it hid, a link's too, and no answer has it.
func TestALinkTheBrowserHidOpensItsPage(t *testing.T) {
	const secret = "AbCdEfGh12345678AbCdEfGh12345678x"
	e := newBrowserEnv(t)
	g := e.connect()
	at := "https://shop.example/pay/" + secret + "/now"
	raw := browser.Page{URL: "https://shop.example/cart", Title: "Your cart", Links: []browser.Link{{Ref: "l1", Label: "Checkout", URL: at}, {Ref: "l2", Label: "Shop", URL: "https://shop.example/"}}}
	page := browser.Mask(raw, 0)
	browser.KeepAddresses(&page, raw)
	if page.At != "" || page.Links[0].At != at || page.Links[0].URL == at || page.Links[1].At != "" {
		t.Fatalf("what the browser says: %+v", page)
	}
	e.b.Pages = map[string]browser.Page{raw.URL: page, at: {URL: fakes.ShopCheckout, Title: "Pay", Text: "the page behind it"}}
	out, sc := e.call(g, browseOpen, map[string]any{"url": raw.URL})
	if code(sc) != "" || strings.Contains(out, secret) || strings.Contains(out, `"at"`) || !strings.Contains(out, page.Links[0].URL) {
		t.Fatalf("the cart: %s", out)
	}
	if out, sc := e.call(g, browseOpen, map[string]any{"url": page.Links[0].URL}); code(sc) != "" || !strings.Contains(out, "the page behind it") {
		t.Errorf("the link as it was told: %s", out)
	}
}

// What the taf itself wrote in an address comes back as it wrote it, from the real browser too; what stands beside it
// that it didn't write stays hidden.
func TestBrowserLiveTellsATafItsOwnAddress(t *testing.T) {
	e, _ := newLiveBrowserEnv(t)
	g := e.connect()
	sent := liveItem + "?area_code=130000"
	for _, tool := range []string{"browse_open", "browse_checkout"} {
		out, sc := e.call(g, tool, map[string]any{"url": sent})
		at := sc["url"]
		if p, ok := sc["page"].(map[string]any); ok {
			at = p["url"]
		}
		if code(sc) != "" || at != sent {
			t.Errorf("%s: %v: %s", tool, at, out)
		}
	}
}

// An address said beside a hidden one stands behind it only where the two differ in nothing but what's hidden.
func TestAHiddenAddressStandsForNoOther(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	hidden := fakes.ShopCheckout + "?checkout_session_id=%5Bmasked%5D"
	for _, at := range []string{
		"https://evil.example/checkout?checkout_session_id=cs_A",
		fakes.ShopCheckout + "/other?checkout_session_id=cs_A",
		fakes.ShopCheckout + "?checkout_session_id=cs_A&to=elsewhere",
		strings.Replace(fakes.ShopCheckout, "https:", "http:", 1) + "?checkout_session_id=cs_A",
	} {
		e.s.dropMasked(t.Context(), g)
		e.s.keepMasked(t.Context(), g, browser.Page{URL: hidden, At: at, Links: []browser.Link{{URL: hidden, At: at}}})
		if u, ok := e.s.unmaskURL(t.Context(), g, hidden); ok {
			t.Errorf("the hidden address opens %s", u)
		}
		if u, ok := e.s.unmaskURL(t.Context(), g, answerURL(at)); ok && isMasked(answerURL(at)) {
			t.Errorf("%s opens %s, which nobody was told", answerURL(at), u)
		}
	}
	real := fakes.ShopCheckout + "?checkout_session_id=cs_A"
	e.s.keepMasked(t.Context(), g, browser.Page{URL: hidden, At: real})
	if u, ok := e.s.unmaskURL(t.Context(), g, hidden); !ok || u != real {
		t.Errorf("its own: %q %v", u, ok)
	}
}

// A hidden address told again with no real one beside it opens nothing: the one kept before may be another page's.
func TestAHiddenAddressWithNoRealOneEndsTheOldOne(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	hidden := fakes.ShopCheckout + "?checkout_session_id=%5Bmasked%5D"
	at := fakes.ShopCheckout + "?checkout_session_id=cs_A"
	for name, second := range map[string]browser.Page{
		"the page's": {URL: hidden},
		"a link's":   {URL: fakes.ShopItem, Links: []browser.Link{{URL: hidden}}},
	} {
		e.s.dropMasked(t.Context(), g)
		e.s.keepMasked(t.Context(), g, browser.Page{URL: hidden, At: at})
		if u, ok := e.s.unmaskURL(t.Context(), g, hidden); !ok || u != at {
			t.Fatalf("%s: kept: %q %v", name, u, ok)
		}
		e.s.keepMasked(t.Context(), g, second)
		if u, ok := e.s.unmaskURL(t.Context(), g, hidden); ok {
			t.Errorf("%s: it still opens %s", name, u)
		}
	}
}
