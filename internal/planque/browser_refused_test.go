package planque

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/stepkey"
)

// A site that refuses the hosted browser (a captcha, a bot check, a denied or
// empty page, as the worker reads it) stops the route there: the call is
// refused with site_refused, the grant records the site with when and why,
// its view lists it, and no later call opens that site again in the hosted
// browser. A site that doesn't refuse is opened as before.
func TestASiteThatRefusesTheHostedBrowserStopsThatRoute(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	ctx := context.Background()
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("a site that doesn't refuse: %s", out)
	}
	item := e.b.PageOf(fakes.ShopItem)
	item.Refused = browser.RefusedCaptcha
	e.b.Pages = map[string]browser.Page{fakes.ShopItem: item}
	out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != browser.CodeSiteRefused || sc["why"] != browser.RefusedCaptcha || !strings.Contains(out, "refused automated browsing") {
		t.Fatalf("a captcha: %s", out)
	}
	// What's so is said, so the job ends whole: nothing was read, and the address the person approved is theirs, carried
	// as it was asked, byte for byte, in the answer's data and its words, to give them as it is.
	if !strings.Contains(out, "Nothing on this page was read. The address this call was asked to open is theirs to open themselves, and they're to be given it as it is, after what was found: it's the last line below") ||
		!strings.HasSuffix(out, "\n"+fakes.ShopItem) || sc["address"] != fakes.ShopItem || strings.Contains(out, "may be given") {
		t.Fatalf("a refusal that leaves the person without their address: %s %v", out, sc)
	}
	// The site refused this very call, so it got its request: said as the site's, with what it got, never as planque's.
	if !strings.HasPrefix(out, "Refused by the site: ") || !strings.Contains(out, "The site got this page's address and nothing more.") || strings.Contains(out, "Nothing was sent") {
		t.Fatalf("a site's own refusal told as if nothing reached it: %s", out)
	}
	now, _ := e.s.loadGrant(ctx, tenant, g.ID)
	if len(now.BrowserRefused) != 1 || now.BrowserRefused[0].Site != browser.Site(fakes.ShopItem) || now.BrowserRefused[0].Why != browser.RefusedCaptcha || now.BrowserRefused[0].At.IsZero() {
		t.Fatalf("the grant's record: %+v", now.BrowserRefused)
	}
	if v := e.s.view(nil, now); len(v.BrowserRefused) != 1 {
		t.Fatalf("the view: %+v", v.BrowserRefused)
	}
	// Refused before the browser starts, even once the page no longer says it.
	e.b.Pages = nil
	opened := e.b.Sent()
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopCart}); code(sc) != browser.CodeSiteRefused || sc["address"] != fakes.ShopCart {
		t.Fatalf("the refused site opened again, or its answer named another address than this call's: %s %v", out, sc)
	} else if !strings.HasPrefix(out, "Refused by planque: ") || !strings.Contains(out, "Nothing was sent.") || strings.Contains(out, "The site got") {
		// planque stopped it before anything went: that is so, and said.
		t.Fatalf("a call planque stopped, told as if the site got it: %s", out)
	}
	if e.b.Sent() != opened {
		t.Fatal("the browser ran for a refused site")
	}
	now, _ = e.s.loadGrant(ctx, tenant, g.ID)
	if len(now.BrowserRefused) != 1 {
		t.Fatalf("recorded twice: %+v", now.BrowserRefused)
	}
}

// A step whose page the site refuses stops the steps there: the steps before
// it ran, and the site is recorded.
func TestAStepTheSiteRefusesStopsTheSteps(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	cart := e.b.PageOf(fakes.ShopCart)
	cart.Refused = browser.RefusedBotCheck
	e.b.Pages = map[string]browser.Page{fakes.ShopCart: cart}
	out, sc := e.call(g, browseAct, map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": []map[string]any{{"click": "add", "label": "Add to cart", "submits": true}, {"click": "add", "label": "Add to cart", "submits": true}}})
	if code(sc) != browser.CodeSiteRefused || sc["steps_run"] != float64(1) || !strings.Contains(out, "The steps before it ran") {
		t.Fatalf("a refused step: %s", out)
	}
	// The site refused the step itself, after others reached it: said as the site's, never as planque's stop.
	if !strings.HasPrefix(out, "Refused by the site: ") || strings.Contains(out, "Refused by planque") || sc["sent"] != true {
		t.Fatalf("a step the site refused, told as planque's: %s %v", out, sc)
	}
	// A step already reached the site: this isn't the end where an address is handed back, and none is to be given.
	if sc["address"] != nil || strings.Contains(strings.ToLower(out), "to be given it") || strings.Contains(out, "asked to open is theirs") || !strings.Contains(out, "Nothing on this page was read.") {
		t.Fatalf("a refused step after one was sent names an address to give: %s %v", out, sc)
	}
	now, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
	if len(now.BrowserRefused) != 1 || now.BrowserRefused[0].Why != browser.RefusedBotCheck {
		t.Fatalf("the grant's record: %+v", now.BrowserRefused)
	}
}

// A refusal is recorded as the site the grant lists, not the host the page
// ended on: a captcha on www.shop.example, for a grant listing shop.example,
// is shop.example's, and stops shop.example and every host under it.
func TestARefusalIsTheListedSites(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	www := "https://www.shop.example/item/pen"
	item := e.b.PageOf(fakes.ShopItem)
	item.URL, item.Refused = www, browser.RefusedCaptcha
	e.b.Pages = map[string]browser.Page{www: item}
	if out, sc := e.call(g, browseOpen, map[string]any{"url": www}); code(sc) != browser.CodeSiteRefused || sc["site"] != "shop.example" {
		t.Fatalf("a refusal on www.: %s", out)
	}
	now, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
	if len(now.BrowserRefused) != 1 || now.BrowserRefused[0].Site != "shop.example" {
		t.Fatalf("recorded as %+v, want the listed shop.example", now.BrowserRefused)
	}
	e.b.Pages = nil
	opened := e.b.Sent()
	for _, u := range []string{fakes.ShopCart, "https://checkout.shop.example/pay", "https://WWW.Shop.Example./item/pen"} {
		if out, sc := e.call(g, browseOpen, map[string]any{"url": u}); code(sc) != browser.CodeSiteRefused {
			t.Errorf("%s opened after the refusal: %s", u, out)
		}
	}
	if e.b.Sent() != opened {
		t.Error("the browser ran for a refused site")
	}
}

// A refusal on one listed site doesn't stop another the grant lists, nor a
// site whose name only ends the same way.
func TestARefusalStopsOnlyItsOwnSite(t *testing.T) {
	yes := func(g *Grant, raw string) bool { return refusedSite(g, raw) != nil }
	g := &Grant{Request: Request{Browser: &BrowserRequest{Sites: []string{"shop.example", "pay.shop.example", "other.example"}}}}
	if got := listedSite(g, "https://a.pay.shop.example/x"); got != "shop.example" {
		t.Errorf("listed site of a.pay.shop.example: %s, want the broadest, shop.example", got)
	}
	if got := listedSite(g, "https://WWW.Shop.Example./x"); got != "shop.example" {
		t.Errorf("listed site of WWW.Shop.Example.: %s", got)
	}
	g.BrowserRefused = []RefusedSite{{Site: listedSite(g, "https://www.shop.example/")}}
	for raw, want := range map[string]bool{
		"https://shop.example/":         true,
		"https://pay.shop.example/":     true,
		"https://other.example/":        false,
		"https://notshop.example/":      false,
		"https://shop.example.evil.io/": false,
	} {
		if yes(g, raw) != want {
			t.Errorf("%s refused: %v, want %v", raw, !want, want)
		}
	}
	// A record from before (a raw host) still stops that host and its own.
	g.BrowserRefused = []RefusedSite{{Site: "www.other.example"}}
	if !yes(g, "https://www.other.example/a") || !yes(g, "https://other.example/") || yes(g, "https://shop.example/") {
		t.Error("an older host record")
	}
}

// refuse records on the grant that shop.example refused the hosted browser.
func (e *browserEnv) refuse(g *Grant) {
	e.t.Helper()
	now, err := e.s.loadGrant(context.Background(), tenant, g.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	now.BrowserRefused = []RefusedSite{{Site: "shop.example", At: time.Now().UTC(), Why: browser.RefusedCaptcha}}
	if err := e.s.saveGrant(context.Background(), now); err != nil {
		e.t.Fatal(err)
	}
	*g = *now
}

// A pay whose checkout page the site refuses when the pay opens it is the site's refusal: the site got the page's address
// and nothing more, nothing is ordered, and no address is handed back, since a checkout's link can carry a session or a
// payment's reference.
func TestAPayWhoseCheckoutTheSiteRefusesIsTheSites(t *testing.T) {
	e, g := newHandEnv(t)
	e.s.ChromeSigner = stepkey.Local{Key: mustKey(t)}
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("read: %v", sc)
	}
	co := e.b.PageOf(fakes.ShopCheckout)
	co.Refused = browser.RefusedBotCheck
	e.b.Pages = map[string]browser.Page{fakes.ShopCheckout: co}
	out, sc := e.call(g, browsePay, map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
	if code(sc) != browser.CodeSiteRefused || sc["sent"] != false || sc["address"] != nil || strings.Contains(out, fakes.ShopCheckout) || len(e.b.Orders) != 0 {
		t.Fatalf("a pay whose checkout the site refused: %s %v, orders %v", out, sc, e.b.Orders)
	}
	if !strings.HasPrefix(out, "Refused by the site: ") || !strings.Contains(out, "The site got this page's address and nothing more.") || strings.Contains(out, "Nothing was sent") {
		t.Fatalf("a pay's checkout the site refused, told as planque's stop: %s", out)
	}
}

// No tool opens a refused site in the hosted browser again: a pay (read
// before the refusal), its describe, and a hand-over are refused before any
// session starts, and nothing is ordered.
func TestARefusedSiteIsNeitherPaidNorHandedOver(t *testing.T) {
	e, g := newHandEnv(t)
	e.s.ChromeSigner = stepkey.Local{Key: mustKey(t)}
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("read: %v", sc)
	}
	e.refuse(g)
	sessions := e.b.Sessions
	// A pay hands back no address: a checkout's link can carry a session or a payment's reference.
	if out, sc := e.call(g, browsePay, map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != browser.CodeSiteRefused || sc["address"] != nil || strings.Contains(out, fakes.ShopCheckout) {
		t.Errorf("a pay at a refused site, or one that hands back its address: %s %v", out, sc)
	}
	if out, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); code(sc) != browser.CodeSiteRefused || sc["address"] != nil || strings.Contains(out, fakes.ShopCheckout) {
		t.Errorf("a checkout at a refused site hands back its address: %s %v", out, sc)
	}
	if _, sc := e.describePay(g, "op_r", "op_r:describe", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != browser.CodeSiteRefused || sc["browser_block"] != nil {
		t.Errorf("a describe at a refused site: %v", sc)
	}
	if out, sc := e.call(g, browseHand, map[string]any{"url": fakes.ShopLogin, "words": "Sign in here, then tap Done"}); code(sc) != browser.CodeSiteRefused {
		t.Errorf("a hand-over at a refused site: %s", out)
	}
	if e.b.Sessions != sessions || len(e.b.Orders) != 0 {
		t.Errorf("sessions %d → %d, orders %v", sessions, e.b.Sessions, e.b.Orders)
	}
}

// A refusal after something reached the site hands back no address, whoever calls it with one: it isn't the end where the
// address a look was asked to open is its person's, as it is.
func TestARefusalAfterSomethingWasSentHandsBackNoAddress(t *testing.T) {
	for name, res := range map[string]map[string]any{
		"the hosted browser": refusedBySite(RefusedSite{Site: "shop.example", Why: browser.RefusedBotCheck}, true, true, "https://shop.example/item"),
		"the owner's Chrome": chromeSiteRefused(browser.RefusedBotCheck, true, "https://shop.example/item"),
	} {
		sc := res["structuredContent"].(map[string]any)
		if sc["address"] != nil || strings.Contains(fmt.Sprint(res), "https://shop.example/item") {
			t.Errorf("%s, sent: %v", name, res)
		}
	}
	if sc := refusedBySite(RefusedSite{Site: "shop.example", Why: browser.RefusedBotCheck}, true, false, "https://shop.example/item")["structuredContent"].(map[string]any); sc["address"] != "https://shop.example/item" {
		t.Errorf("nothing sent, and no address: %v", sc)
	}
}

// A refused look at an address with a masked part hands back that address as the taf sent it, masked: the real value, which
// planque swapped in to open the page, is in neither its words nor its data, as in every answer that tells an address.
func TestARefusedLookAtAMaskedAddressHandsItBackMasked(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	const secret = "cs_live_SECRET123"
	real := fakes.ShopItem + "?session_id=" + secret
	list := "https://shop.example/list"
	e.b.Pages = map[string]browser.Page{list: {URL: list, Title: "Items", Text: "A pen",
		Links: []browser.Link{{Ref: "pen", Label: "The pen", URL: real}}}}
	if out, sc := e.call(g, browseOpen, map[string]any{"url": list}); code(sc) != "" || strings.Contains(out, secret) {
		t.Fatalf("the list: %s", out)
	}
	masked := answerURL(real)
	if !isMasked(masked) {
		t.Fatalf("the link isn't answered masked: %s", masked)
	}
	e.b.Pages[real] = browser.Page{URL: real, Title: "Check", Refused: browser.RefusedCaptcha}
	out, sc := e.call(g, browseOpen, map[string]any{"url": masked})
	if code(sc) != browser.CodeSiteRefused {
		t.Fatalf("a refused look at the masked address: %s %v", out, sc)
	}
	if strings.Contains(out, secret) || strings.Contains(fmt.Sprint(sc), secret) || sc["address"] != masked || !strings.HasSuffix(out, "\n"+masked) {
		t.Fatalf("the refusal hands back the real value, or not the masked address as sent: %s %v", out, sc)
	}
}
