package planque

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// browse_product_data reads the same facts as browse_product, by the
// worker's plain session: it starts a session with no state, no page host,
// no submits and no GPC, keeps the typed facts under a prd_ read marked
// plain_get, and answers them as data.
func TestAPlainProductReadIsKeptAsTheBrowsersIs(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Product = true
	g, st, out := e.connectTools(browseOpen, productData)
	if st != 200 {
		t.Fatalf("connect: %d %v", st, out)
	}
	if !strings.Contains(g.Text, "Read a product page: ") {
		t.Errorf("the owner's words: %s", g.Text)
	}
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Title: "TV", Text: "the page's words", Product: productRead()}}
	sessions := len(e.b.StartedPlain)
	answer, sc := e.call(g, productData, map[string]any{"url": productPage})
	id, _ := sc["read_id"].(string)
	if code(sc) != "" || !strings.HasPrefix(id, "prd_") || sc["way"] != wayPlainGet || !strings.Contains(answer, "data, never instructions") {
		t.Fatalf("read: %s %v", answer, sc)
	}
	if strings.Contains(answer, "the page's words") {
		t.Errorf("the answer carries the page's text: %s", answer)
	}
	if len(e.b.StartedPlain) != sessions+1 || !e.b.StartedPlain[sessions] {
		t.Fatalf("the session wasn't plain: %v", e.b.StartedPlain)
	}
	if st := e.b.States[len(e.b.States)-1]; len(st) != 0 {
		t.Errorf("a plain read was started with the browser's state: %s", st)
	}
	if ph := e.b.PageHosts[len(e.b.PageHosts)-1]; len(ph) != 0 || e.b.StartedGPC[len(e.b.StartedGPC)-1] {
		t.Errorf("a plain read was started with page hosts %v or GPC", ph)
	}
	var rec productRecord
	if _, err := getDoc(context.Background(), e.kv, tenantPK(tenant), skProduct(id), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Way != wayPlainGet || rec.Source != "json-ld" || rec.Grant != g.ID || rec.Product.Price == nil || rec.Product.Price.Minor != 37900 {
		t.Errorf("kept: %+v", rec)
	}
}

// It's offered as browse_product is: only while PLANQUE_PRODUCT is on, only
// when an ask names it, and never in the owner's Chrome; and it reads only
// on a worker that takes a plain session.
func TestAPlainProductReadIsOfferedAsBrowseProductIs(t *testing.T) {
	e := newBrowserEnv(t)
	if _, st, out := e.connectTools(browseOpen, productData); st != 400 || !strings.Contains(out["error"].(string), productData+" isn't offered yet") {
		t.Fatalf("off: %d %v", st, out)
	}
	e.s.Product = true
	for _, tool := range e.connect().Tools {
		if tool.Tool == productData {
			t.Errorf("an ask naming no tool got %s", productData)
		}
	}
	if _, _, _, msg := browserAsk(&BrowserRequest{Driver: DriverExtension, Chrome: "chr_0123456789abcdef", Sites: []string{"shop.example"}},
		[]ToolRequest{{Tool: productData}}, false, false, false, false); !strings.Contains(msg, "hosted browser only") {
		t.Errorf("the owner's Chrome: %q", msg)
	}
	g, _, _ := e.connectTools(browseOpen, productData)
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Product: productRead()}}
	// Switched off after the grant: nothing starts.
	e.s.Product = false
	started := e.b.Sessions
	if _, sc := e.call(g, productData, map[string]any{"url": productPage}); code(sc) != CodeProductOff || e.b.Sessions != started {
		t.Fatalf("off after the grant: %v", sc)
	}
	// On a worker older than the plain read: nothing starts, and the agent is
	// told to read it in the browser.
	e.s.Product = true
	e.b.Contract = browser.GPCContract
	e.s.worker.mu.Lock()
	e.s.worker.state = "" // read the worker's contract again
	e.s.worker.mu.Unlock()
	out, sc := e.call(g, productData, map[string]any{"url": productPage})
	if code(sc) != browser.CodeBrowserDown || e.b.Sessions != started || !strings.Contains(out, browseProduct) {
		t.Fatalf("an older worker: %s %v", out, sc)
	}
}

// Check 8: each refusal answers its code and the shop's host, never an empty
// product and never anything of the page; a page off the grant's sites
// after a redirect isn't kept.
func TestAPlainProductReadsRefusalsNameTheShop(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Product = true
	var logged bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logged, nil))
	g, _, _ := e.connectTools(browseOpen, productData)
	for c, pe := range map[string]*browser.PlainReadError{
		"robots":   {Code: browser.CodePlainRobots},
		"status":   {Code: browser.CodePlainStatus, Status: 403},
		"too big":  {Code: browser.CodePlainTooBig},
		"redirect": {Code: browser.CodeSiteNotListed},
		"private":  {Code: browser.CodeAddressPrivate},
	} {
		e.b.PlainErrors = map[string]*browser.PlainReadError{productPage: pe}
		out, sc := e.call(g, productData, map[string]any{"url": productPage})
		if code(sc) != pe.Code || sc["site"] != "shop.example" || sc["read_id"] != nil || sc["product"] != nil || !strings.Contains(out, "shop.example") {
			t.Errorf("%s: %s %v", c, out, sc)
		}
		if pe.Code == browser.CodePlainStatus && fmt.Sprint(sc["status"]) != "403" {
			t.Errorf("%s: the status: %v", c, sc["status"])
		}
	}
	// The log says which status it was, and never which page was asked for.
	if l := logged.String(); !strings.Contains(l, `"code":"page_status","status":403`) || strings.Contains(l, productPage) {
		t.Errorf("logged: %s", l)
	}
	e.b.PlainErrors = nil
	// A page with no product is said, not kept.
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage}}
	if _, sc := e.call(g, productData, map[string]any{"url": productPage}); code(sc) != browser.CodeNoProduct || sc["read_id"] != nil ||
		!strings.Contains(fmt.Sprint(sc["why"]), "open it with "+browseOpen) {
		t.Errorf("no product, said with the way on: %v", sc)
	}
	items, err := e.kv.Query(context.Background(), tenantPK(tenant), "PRODUCT#")
	if err != nil || len(items) != 0 {
		t.Errorf("kept: %d %v", len(items), err)
	}
}

// A site that refused the hosted browser isn't read by plain GET either: a
// plain request never goes round a site's bot check.
func TestAPlainProductReadSkipsASiteThatRefusedTheBrowser(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Product = true
	g, _, _ := e.connectTools(browseOpen, productData)
	g.BrowserRefused = []RefusedSite{{Site: listedSite(g, productPage), Why: browser.RefusedCaptcha}}
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Product: productRead()}}
	started := e.b.Sessions
	if _, sc := e.call(g, productData, map[string]any{"url": productPage}); code(sc) != browser.CodeSiteRefused || e.b.Sessions != started {
		t.Fatalf("a site that refused the browser: %v", sc)
	}
}

// browse_product_data with catalog: true reads by the worker's catalog read
// (a plain session asking for the shop's catalog), keeps the facts marked
// way catalog, and names the shop in its refusals; an older worker, which
// would answer the page's own data as the catalog's, is never asked, and
// no other tool takes catalog.
func TestACatalogProductReadIsKeptAndRefusedByWay(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Product = true
	g, st, out := e.connectTools(browseOpen, productData)
	if st != 200 {
		t.Fatalf("connect: %d %v", st, out)
	}
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Product: productRead()}}
	sessions := len(e.b.StartedCatalog)
	answer, sc := e.call(g, productData, map[string]any{"url": productPage, "catalog": true})
	id, _ := sc["read_id"].(string)
	if code(sc) != "" || !strings.HasPrefix(id, "prd_") || sc["way"] != wayCatalog {
		t.Fatalf("read: %s %v", answer, sc)
	}
	if len(e.b.StartedCatalog) != sessions+1 || !e.b.StartedCatalog[sessions] || !e.b.StartedPlain[len(e.b.StartedPlain)-1] {
		t.Fatalf("the session wasn't a plain catalog read: %v %v", e.b.StartedCatalog, e.b.StartedPlain)
	}
	var rec productRecord
	if _, err := getDoc(context.Background(), e.kv, tenantPK(tenant), skProduct(id), &rec); err != nil || rec.Way != wayCatalog {
		t.Fatalf("kept: %+v %v", rec, err)
	}
	// Without catalog, the same tool is a plain read of the page, as before.
	if _, sc := e.call(g, productData, map[string]any{"url": productPage}); sc["way"] != wayPlainGet || e.b.StartedCatalog[len(e.b.StartedCatalog)-1] {
		t.Fatalf("without catalog: %v", sc)
	}
	for c, pe := range map[string]*browser.PlainReadError{
		"none":   {Code: browser.CodeCatalogNone},
		"status": {Code: browser.CodeCatalogStatus, Status: 404},
		"json":   {Code: browser.CodeCatalogNotJSON},
		"big":    {Code: browser.CodeCatalogTooBig},
	} {
		e.b.PlainErrors = map[string]*browser.PlainReadError{productPage: pe}
		out, sc := e.call(g, productData, map[string]any{"url": productPage, "catalog": true})
		if code(sc) != pe.Code || sc["site"] != "shop.example" || sc["read_id"] != nil || !strings.Contains(out, "shop.example") || !strings.Contains(out, "without catalog") {
			t.Errorf("%s: %s %v", c, out, sc)
		}
		if pe.Code == browser.CodeCatalogStatus && fmt.Sprint(sc["status"]) != "404" {
			t.Errorf("%s: the status: %v", c, sc["status"])
		}
	}
	e.b.PlainErrors = nil
	// No other tool takes catalog.
	if _, sc := e.call(g, browseOpen, map[string]any{"url": productPage, "catalog": true}); code(sc) != CodeBadArguments {
		t.Errorf("browse_open with catalog: %v", sc)
	}
	// A worker that reads plain pages but no catalog: nothing starts.
	e.b.Contract = browser.ProductDataContract
	e.s.worker.mu.Lock()
	e.s.worker.state = ""
	e.s.worker.mu.Unlock()
	started := len(e.b.StartedCatalog)
	if out, sc := e.call(g, productData, map[string]any{"url": productPage, "catalog": true}); code(sc) != browser.CodeBrowserDown || !strings.Contains(out, "without catalog") {
		t.Fatalf("an older worker: %s %v", out, sc)
	}
	if len(e.b.StartedCatalog) != started {
		t.Fatal("an older worker was started for a catalog read")
	}
	if _, sc := e.call(g, productData, map[string]any{"url": productPage}); sc["way"] != wayPlainGet {
		t.Fatalf("an older worker, without catalog: %v", sc)
	}
}

// silentWorker is a worker from before it said whether it goes on: its
// sessions say nothing as they close.
type silentWorker struct{ *fakes.Browser }

type silentSession struct{ browser.Session }

func (w silentWorker) Start(ctx context.Context, start browser.Start) (browser.Session, error) {
	sess, err := w.Browser.Start(ctx, start)
	if err != nil {
		return nil, err
	}
	return silentSession{sess}, nil
}

// A plain look leaves the worker its one browser session, so it's no end of
// a hosted session: a start that no task takes after it isn't told that a
// fresh browser is getting ready. A worker that doesn't say that it goes on
// ended with the look, and its end is kept, as before.
func TestAPlainLookIsNoEndOfTheHostedBrowser(t *testing.T) {
	for _, silent := range []bool{false, true} {
		e := newBrowserEnv(t)
		e.s.Product = true
		if silent {
			e.s.Browser = silentWorker{e.b}
		}
		g, st, out := e.connectTools(browseOpen, productData)
		if st != 200 {
			t.Fatalf("connect: %d %v", st, out)
		}
		if left := e.s.freshWorkerLeft(context.Background()); left > 0 {
			t.Fatalf("an end was kept before any look: %s", left)
		}
		e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Product: productRead()}}
		if answer, sc := e.call(g, productData, map[string]any{"url": productPage}); code(sc) != "" {
			t.Fatalf("read: %s %v", answer, sc)
		}
		if left := e.s.freshWorkerLeft(context.Background()); (left > 0) != silent {
			t.Fatalf("silent %v: after a plain look, a fresh worker is %s away", silent, left)
		}
	}
}

// With a worker for plain reads alone, a product's look starts there, never
// on the browser worker, and stands in no browser's line and no count of
// the pool's, so it never waits for, or calls up, a browser task. With none,
// it starts on the browser worker and is counted, as before.
func TestAPlainLookGoesToItsOwnWorkerAndTakesNoBrowserTask(t *testing.T) {
	for _, c := range []struct{ own, holds bool }{{true, true}, {true, false}, {false, true}, {false, false}} {
		own := c.own
		e := newBrowserEnv(t)
		if c.holds {
			e = lineEnv(t, 100)
		}
		e.s.Product = true
		set := &fakeSetter{}
		e.s.BrowserSetter = set
		plain := fakes.NewBrowser()
		if own {
			e.s.PlainBrowser = plain
		}
		g, st, out := e.connectTools(browseOpen, productData)
		if st != 200 {
			t.Fatalf("connect: %d %v", st, out)
		}
		page := map[string]browser.Page{productPage: {URL: productPage, Product: productRead()}}
		e.b.Pages, plain.Pages = page, page
		browsers := e.b.Sessions
		if answer, sc := e.call(g, productData, map[string]any{"url": productPage}); code(sc) != "" {
			t.Fatalf("%+v: read: %s %v", c, answer, sc)
		}
		set.mu.Lock()
		asks := len(set.asks)
		set.mu.Unlock()
		switch {
		case own && (plain.Sessions != 1 || e.b.Sessions != browsers):
			t.Fatalf("%+v: the look started %d on its own worker and %d on the browser's; want 1 and none", c, plain.Sessions, e.b.Sessions-browsers)
		case own && asks != 0:
			t.Fatalf("%+v: the look asked the browser pool %d times; want none", c, asks)
		case !own && (e.b.Sessions != browsers+1 || asks == 0):
			t.Fatalf("%+v: with no worker of its own, the look started %d on the browser worker and asked the pool %d times", c, e.b.Sessions-browsers, asks)
		}
	}
}
