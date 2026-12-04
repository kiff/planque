package planque

import (
	"bytes"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// A checkout whose address holds its session: the taf only ever reads it
// masked, passes it back masked, and planque reopens the real one, for this
// grant and within the hour. The real value reaches no answer and no log.
func TestAMaskedCheckoutAddressIsReopenedWithItsSession(t *testing.T) {
	e := newBrowserEnv(t)
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	g := e.connect()
	e.s.BrowserPay, e.s.BrowserPaySites = true, []string{"shop.example"}
	const secret = "cs_live_SECRET123"
	session := fakes.ShopCheckout + "?checkout_session_id=" + secret
	cart := "https://shop.example/cart2"
	e.b.Pages = map[string]browser.Page{cart: {URL: cart, Title: "Your cart", Text: "Blue pen × 2: 2.50 EUR",
		Links: []browser.Link{{Ref: "checkout", Label: "Checkout", URL: session}}}}

	out, sc := e.call(g, browseOpen, map[string]any{"url": cart})
	if code(sc) != "" || strings.Contains(out, secret) {
		t.Fatalf("the cart: %s", out)
	}
	masked := answerURL(session)
	if !isMasked(masked) || !strings.Contains(out, masked) {
		t.Fatalf("the cart's checkout link isn't answered masked (%s): %s", masked, out)
	}

	// The checkout read and the pay, on the masked address the taf was given.
	out, sc = e.call(g, browseCheckout, map[string]any{"url": masked})
	if code(sc) != "" || sc["total"] == nil || strings.Contains(out, secret) {
		t.Fatalf("the checkout on its masked address: %s %v", out, sc)
	}
	out, sc = e.call(g, browsePay, map[string]any{"url": masked, "ref": "place"})
	if code(sc) != "" || len(e.b.Orders) != 1 || strings.Contains(out, secret) {
		t.Fatalf("the pay on its masked address: %s %v (orders %v)", out, sc, e.b.Orders)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("a log line holds the real address: %s", logs.String())
	}

	// A masked address planque didn't answer, or spliced into another one: refused.
	for _, u := range []string{fakes.ShopCheckout + "?checkout_session_id=%5Bmasked%5D&x=1", "https://shop.example/elsewhere?x=" + masked} {
		if _, sc := e.call(g, browseOpen, map[string]any{"url": u}); code(sc) != CodeMaskedAddress {
			t.Errorf("%s: %v", u, sc)
		}
	}
	// Another grant isn't given this one's address.
	other := &Grant{ID: "grt_other", Tenant: g.Tenant}
	if _, ok := e.s.unmaskURL(t.Context(), other, masked); ok {
		t.Error("another grant resolves this one's address")
	}
	// Past the hour, refused, whatever the table still holds.
	if _, ok := e.s.unmaskURL(t.Context(), g, masked); !ok {
		t.Fatal("within the hour, it resolves")
	}
	e.s.Now = func() time.Time { return time.Now().Add(maskedKept + time.Minute) }
	if _, ok := e.s.unmaskURL(t.Context(), g, masked); ok {
		t.Error("past the hour, it still resolves")
	}
}

// Two real addresses that mask the same resolve to neither, and a grant's
// sign-ins going takes its masked addresses with them.
func TestAnAmbiguousOrForgottenMaskedAddressIsRefused(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := t.Context()
	one := fakes.ShopCheckout + "?checkout_session_id=cs_A"
	two := fakes.ShopCheckout + "?checkout_session_id=cs_B"
	if answerURL(one) != answerURL(two) {
		t.Fatalf("the two don't mask alike: %s %s", answerURL(one), answerURL(two))
	}
	e.s.keepMasked(ctx, g, browser.Page{URL: one})
	if u, ok := e.s.unmaskURL(ctx, g, answerURL(one)); !ok || u != one {
		t.Fatalf("one alone: %q %v", u, ok)
	}
	e.s.keepMasked(ctx, g, browser.Page{URL: two})
	if _, ok := e.s.unmaskURL(ctx, g, answerURL(one)); ok {
		t.Fatal("two real addresses behind one masked address resolved")
	}

	three := fakes.ShopCheckout + "?order_key=k_C"
	e.s.keepMasked(ctx, g, browser.Page{URL: three})
	if _, ok := e.s.unmaskURL(ctx, g, answerURL(three)); !ok {
		t.Fatal("kept before the wipe")
	}
	if err := e.s.wipeBrowserState(ctx, g); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.s.unmaskURL(ctx, g, answerURL(three)); ok {
		t.Fatal("a masked address outlived the grant's sign-ins")
	}
}

// Two answers racing to mask two real checkouts to one address leave it
// ambiguous, never the last one written.
func TestRacingMaskedAddressesAreAmbiguous(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := t.Context()
	for run := 0; run < 50; run++ {
		e.s.dropMasked(ctx, g)
		one := fakes.ShopCheckout + "?checkout_session_id=cs_A" + strconv.Itoa(run)
		two := fakes.ShopCheckout + "?checkout_session_id=cs_B" + strconv.Itoa(run)
		var wg sync.WaitGroup
		for _, u := range []string{one, two} {
			wg.Add(1)
			go func(u string) {
				defer wg.Done()
				e.s.keepMasked(ctx, g, browser.Page{URL: u})
			}(u)
		}
		wg.Wait()
		if got, ok := e.s.unmaskURL(ctx, g, answerURL(one)); ok {
			t.Fatalf("run %d: two racing answers left %q resolvable", run, got)
		}
	}
}

// An answer past the per-answer cap keeps nothing new, and an address kept
// before under the same masked one no longer resolves.
func TestAMaskedAddressPastTheCapDoesntResolveToAnOlderOne(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := t.Context()
	old := fakes.ShopCheckout + "?checkout_session_id=cs_OLD"
	e.s.keepMasked(ctx, g, browser.Page{URL: old})
	if _, ok := e.s.unmaskURL(ctx, g, answerURL(old)); !ok {
		t.Fatal("kept")
	}
	page := browser.Page{URL: "https://shop.example/list"}
	for i := 0; i < maskedPerAnswer; i++ {
		page.Links = append(page.Links, browser.Link{URL: fmt.Sprintf("https://shop.example/p%d?token=t%d", i, i)})
	}
	page.Links = append(page.Links, browser.Link{URL: fakes.ShopCheckout + "?checkout_session_id=cs_NEW"})
	e.s.keepMasked(ctx, g, page)
	if _, ok := e.s.unmaskURL(ctx, g, answerURL(old)); ok {
		t.Fatal("past the cap, the older real address still resolves for the newer link")
	}
}
