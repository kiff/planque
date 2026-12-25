package planque

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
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
	// On with no test shop listed, the same: it pays nowhere, so it isn't offered.
	listed := e.s.BrowserPaySites
	e.s.BrowserPay, e.s.BrowserPaySites = true, nil
	st, out = e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}, "currency": "EUR"},
		"tools": []map[string]any{{"tool": browseCheckout}, {"tool": browsePay}}})
	if st != 400 {
		t.Fatalf("browse_pay asked for, paying on with no shop listed: %d %v", st, out)
	}
	e.s.BrowserPay, e.s.BrowserPaySites = false, listed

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
	// A test shop's own function host, under a cloud name anyone deploys under, is its own name.
	for _, own := range []string{"abc123def.lambda-url.eu-west-1.on.aws", "dx7jqb5aqxlyxvoiwoyiuysxxi0hmimy.lambda-url.ap-south-1.on.aws"} {
		if got, err := BrowserPaySitesFrom(own); err != nil || len(got) != 1 {
			t.Fatalf("a function's own host, %s: %v %v", own, got, err)
		}
	}
	if got, err := BrowserPaySitesFrom(""); err != nil || got != nil {
		t.Fatalf("unset: %v %v", got, err)
	}
	for _, bad := range []string{"https://shop.example", "shop.example/checkout", "shop.example:443", "example", "co.uk", "fr", "myshopify.com", "a-shop.myshopify.com",
		// A parent of a shared host takes everyone's hosts under it.
		"on.aws", "eu-west-1.on.aws", "lambda-url.eu-west-1.on.aws", "googleusercontent.com", "aws", "pages.dev",
		// By shape, not by a list of regions: any region's, and AWS services' names.
		"lambda-url.ap-south-1.on.aws", "us-west-2.on.aws", "lambda-url.us-west-2.on.aws", "x.y.lambda-url.eu-west-1.on.aws",
		"s3.amazonaws.com", "execute-api.eu-west-1.amazonaws.com", "abc.execute-api.eu-west-1.amazonaws.com", "amazonaws.com",
		// Nor a parent of a host shared by path: it takes the shared host by suffix.
		"googleapis.com", "githubusercontent.com", "core.windows.net"} {
		if _, err := BrowserPaySitesFrom(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// A host shared by path serves anyone's content (a bucket, a repository, a
// document) under one name, and a pay site is matched by host alone: every
// such host, and one under it, is refused, saying why.
func TestAPaySiteIsNeverAHostSharedByPath(t *testing.T) {
	for _, h := range pathSharedHosts {
		for _, site := range []string{h, "x." + h} {
			_, err := BrowserPaySitesFrom("shop.example, " + site)
			if h == "s3.amazonaws.com" || browser.PublicSuffix(site) {
				// Refused earlier: a name under amazonaws.com, or a public suffix itself.
				if err == nil {
					t.Errorf("%s was taken", site)
				}
				continue
			}
			if err == nil || !strings.Contains(err.Error(), "anyone's content under its paths") {
				t.Errorf("%s: %v", site, err)
			}
		}
	}
	for _, site := range []string{"storage.googleapis.com", "raw.githubusercontent.com", "gist.githubusercontent.com", "objects.githubusercontent.com",
		"docs.google.com", "drive.google.com", "sites.google.com", "dl.dropboxusercontent.com", "lh3.googleusercontent.com",
		"firebasestorage.googleapis.com", "acct.blob.core.windows.net",
		// Payment providers' hosted checkouts and links: any merchant's checkout there.
		"checkout.stripe.com", "buy.stripe.com", "stripe.com", "www.paypal.com", "paypal.com", "paypal.me",
		"checkout.shopify.com", "pay.shopify.com", "shopify.com", "square.link", "pay.sumup.com", "pay.google.com",
		"pay.klarna.com", "pay.mollie.com", "checkoutshopper-live.adyen.com", "checkout.square.site",
		// Anyone's web app, archived page, content by hash, package file, note or shared file.
		"script.google.com", "web.archive.org", "ipfs.io", "dweb.link", "arweave.net", "unpkg.com", "cdn.jsdelivr.net",
		"notion.so", "drive.usercontent.google.com", "onedrive.live.com", "app.box.com", "sourceforge.net", "codepen.io",
		"x.ipfs.io", "www.notion.so"} {
		if _, err := BrowserPaySitesFrom(site); err == nil {
			t.Errorf("%s was taken", site)
		}
	}
}

// A checkout that redirects to another shop (both on the grant's sites, so the
// redirect is allowed) pays nothing there, whether planque pays at that shop
// or not: the page the pay lands on is checked too, before any click.
func TestAPayThatRedirectsToAnotherShopPaysNothing(t *testing.T) {
	for name, paid := range map[string][]string{"one it doesn't pay at": {"shop.example"}, "one it pays at": {"shop.example", "other.example"}} {
		t.Run(name, func(t *testing.T) { payRedirected(t, paid) })
	}
}

func payRedirected(t *testing.T, paid []string) {
	e := newBrowserEnv(t)
	g := e.connectSites("shop.example", "other.example")
	e.s.BrowserPay, e.s.BrowserPaySites = true, paid
	if _, sc := e.call(g, browseCheckout, map[string]any{"url": fakes.Away}); code(sc) != "" || sc["total"] == nil {
		t.Fatalf("the checkout read: %v", sc)
	}
	clicks := e.b.Sent()
	out, sc := e.call(g, browsePay, map[string]any{"url": fakes.Away, "ref": "place"})
	if code(sc) != browser.CodeOtherSite || sc["sent"] != false || sc["url"] != fakes.OtherSite || len(e.b.Orders) != 0 || e.b.Sent() != clicks {
		t.Fatalf("a pay redirected off the listed shop: %s %v", out, sc)
	}
}

// A refused list pays nowhere and stops nothing else: planque runs, says
// browser: {pay: false}, and refuses every pay, and the log names the entry.
func TestARefusedPaySitesListPaysNowhere(t *testing.T) {
	var logs logLines
	sites := PaySitesOrNone("shop.example,co.uk", slog.New(slog.NewJSONHandler(&logs, nil)))
	if sites != nil || !strings.Contains(logs.String(), "co.uk") || !strings.Contains(logs.String(), "pays nowhere") {
		t.Fatalf("a refused list: %v, log %s", sites, logs.String())
	}
	e := newBrowserEnv(t)
	g := e.connect()
	e.s.BrowserPay, e.s.BrowserPaySites = true, sites
	if b, _ := e.connectionsBrowser(); b["pay"] != false {
		t.Fatalf("the connections say: %v", b)
	}
	if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("browsing goes on: %v", sc)
	}
	if _, sc := e.call(g, browseCheckout, map[string]any{"url": fakes.ShopCheckout}); code(sc) != "" {
		t.Fatalf("a checkout read: %v", sc)
	}
	if out, sc := e.call(g, browsePay, map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != CodePayOff || len(e.b.Orders) != 0 {
		t.Fatalf("a pay with a refused list: %s", out)
	}
}

// connectionsBrowser is the account's connections' "browser", as the setup key reads it.
func (e *browserEnv) connectionsBrowser() (map[string]any, int) {
	e.t.Helper()
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, "k_setup")
	b, _ := out["browser"].(map[string]any)
	return b, st
}
