package planque

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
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
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopCart}); code(sc) != browser.CodeSiteRefused {
		t.Fatalf("the refused site opened again: %s", out)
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
	now, _ := e.s.loadGrant(context.Background(), tenant, g.ID)
	if len(now.BrowserRefused) != 1 || now.BrowserRefused[0].Why != browser.RefusedBotCheck {
		t.Fatalf("the grant's record: %+v", now.BrowserRefused)
	}
}
