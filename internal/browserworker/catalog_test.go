package browserworker

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// A Shopify product page: it answers "powered-by: Shopify", states its
// currency in its JSON-LD, and its product as a group with no variant named.
const shopifyPage = `<!doctype html><html><head><title>Notebook</title>
<script type="application/ld+json">{"@context":"https://schema.org","@type":"ProductGroup","name":"Notebook","hasVariant":[
{"@type":"Product","name":"Notebook - Small","offers":{"@type":"Offer","price":"12.00","priceCurrency":"EUR"}},
{"@type":"Product","name":"Notebook - Large","offers":{"@type":"Offer","price":"18.00","priceCurrency":"EUR"}}]}</script></head><body></body></html>`

// Its catalog answer, /products/notebook.json: two variants, each with its
// decimal price; the large one struck through and with a valid EAN-13.
const shopifyCatalog = `{"product":{"title":"Notebook","vendor":"Paperco","variants":[
{"id":11,"title":"Small","price":"12.00","compare_at_price":null,"barcode":"","image_id":null},
{"id":22,"title":"Large","price":"18.00","compare_at_price":"24.00","barcode":"4006381333931","image_id":7}],
"image":{"src":"https://shop.test/cdn/notebook.jpg"},"images":[{"id":7,"src":"//shop.test/cdn/large.jpg"}]}}`

func (sh *plainShop) shopify(path, page string) {
	sh.handle(path, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Powered-By", "Shopify")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})
}

func (sh *plainShop) json(path, body string) {
	sh.handle(path, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(body))
	})
}

func catalogRead(t *testing.T, l *Local, sites []string, u string) (browser.Page, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := l.Start(ctx, browser.Start{Grant: "grt_test", Sites: sites, Plain: true, Catalog: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	return sess.Open(ctx, u)
}

func paths(sh *plainShop) []string {
	p, _ := sh.requests()
	return p
}

// The page's address names a variant: the catalog's answer gives that
// variant, at the page's currency, with its struck-through price, its
// barcode as the GTIN and its own picture; the catalog is read on the page's
// own origin, after the page, under the same robots.txt.
func TestACatalogReadAnswersTheNamedVariant(t *testing.T) {
	sh := newPlainShop(t)
	sh.shopify("/products/notebook", shopifyPage)
	sh.json("/products/notebook.json", shopifyCatalog)
	l, _ := plainLocal(t, sh)
	p, err := catalogRead(t, l, []string{"shop.test"}, "https://shop.test/products/notebook?variant=22")
	if err != nil {
		t.Fatal(err)
	}
	pr, why := browser.CheckProduct(p.Product)
	if why != "" || pr.Name != "Notebook - Large" || pr.Price == nil || pr.Price.Minor != 1800 || pr.Price.Currency != "EUR" ||
		pr.Was == nil || pr.Was.Minor != 2400 || pr.GTIN != "4006381333931" || pr.Brand != "Paperco" || pr.Image != "https://shop.test/cdn/large.jpg" || pr.MPN != "" {
		t.Fatalf("product %+v (%s)", pr, why)
	}
	if p.Product.Source != "catalog" {
		t.Fatalf("source %q", p.Product.Source)
	}
	got := strings.Join(paths(sh), " ")
	if !strings.Contains(got, "/products/notebook?variant=22") || !strings.HasSuffix(got, "shop.test/products/notebook.json") {
		t.Fatalf("requests: %s", got)
	}
}

// Several variants, none named: no product, saying how many, never the
// first. A named variant the catalog doesn't have: no product either. The
// only variant of a product is read without a name.
func TestACatalogReadNeverPicksAVariant(t *testing.T) {
	sh := newPlainShop(t)
	sh.shopify("/products/notebook", shopifyPage)
	sh.json("/products/notebook.json", shopifyCatalog)
	sh.shopify("/products/pen", shopifyPage)
	sh.json("/products/pen.json", `{"product":{"title":"Pen","vendor":"Penco","variants":[{"id":5,"title":"Default Title","price":"2.50","barcode":"4006381333932"}]}}`)
	l, _ := plainLocal(t, sh)
	p, err := catalogRead(t, l, []string{"shop.test"}, "https://shop.test/products/notebook")
	if err != nil {
		t.Fatal(err)
	}
	if _, why := browser.CheckProduct(p.Product); !strings.Contains(why, "2 variants") {
		t.Fatalf("several, none named: %q", why)
	}
	p, err = catalogRead(t, l, []string{"shop.test"}, "https://shop.test/products/notebook?variant=99")
	if err != nil {
		t.Fatal(err)
	}
	if _, why := browser.CheckProduct(p.Product); why == "" {
		t.Fatal("a variant the catalog doesn't have was read")
	}
	p, err = catalogRead(t, l, []string{"shop.test"}, "https://shop.test/products/pen")
	if err != nil {
		t.Fatal(err)
	}
	pr, why := browser.CheckProduct(p.Product)
	// Its barcode's check digit doesn't hold: no GTIN, the rest read.
	if why != "" || pr.Name != "Pen" || pr.Price == nil || pr.Price.Minor != 250 || pr.GTIN != "" {
		t.Fatalf("the only variant: %+v (%s)", pr, why)
	}
}

// The platform comes only from the page's own answer, and only a path from
// it: a page that doesn't say it's a Shopify shop, a WordPress Link naming
// another host, a page off /products/, or a handle that would leave its
// segment, answers no_catalog, and no catalog request is sent anywhere.
func TestACatalogReadTakesOnlyThePagesOwnPath(t *testing.T) {
	sh := newPlainShop(t)
	sh.html("/products/plain", shopifyPage)
	sh.handle("/products/wp", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Link", `<https://elsewhere.test/wp-json/>; rel="https://api.w.org/"`)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(shopifyPage))
	})
	sh.shopify("/pages/about", shopifyPage)
	sh.shopify("/products/..", shopifyPage)
	sh.shopify("/products/a/b", shopifyPage) // the server sees the escaped slash decoded
	l, _ := plainLocal(t, sh, "shop.test", "elsewhere.test")
	for _, path := range []string{"/products/plain", "/products/wp", "/pages/about", "/products/a%2Fb"} {
		if _, err := catalogRead(t, l, []string{"shop.test", "elsewhere.test"}, "https://shop.test"+path); plainCode(err) != browser.CodeCatalogNone {
			t.Errorf("%s: %v, want no_catalog", path, err)
		}
	}
	for _, p := range paths(sh) {
		if strings.HasPrefix(p, "elsewhere.test") || strings.HasSuffix(p, ".json") {
			t.Fatalf("a catalog request was sent: %s", p)
		}
	}
	if catalogAddress(mustURL(t, "https://shop.test/products/.."), http.Header{"Powered-By": {"Shopify"}}) != nil {
		t.Fatal("a .. handle gave a catalog address")
	}
	if c := catalogAddress(mustURL(t, "https://shop.test/en-gb/collections/paper/products/notebook"), http.Header{"Powered-By": {"Shopify"}}); c == nil || c.String() != "https://shop.test/en-gb/products/notebook.json" {
		t.Fatalf("a locale and collection page: %v", c)
	}
}

// The catalog's redirects stay on the page's origin, each hop checked; one
// to another host answers no_catalog and sends nothing there. An HTTP error,
// a body that isn't JSON or one past the cap is answered as such, and
// robots.txt can refuse the catalog alone.
func TestACatalogReadIsHeldToThePagesOriginAndItsCaps(t *testing.T) {
	sh := newPlainShop(t)
	sh.mu.Lock()
	sh.robots = "User-agent: *\nDisallow: /products/closed.json\n"
	sh.mu.Unlock()
	for _, h := range []string{"off", "moved", "gone", "html", "typed", "big", "closed"} {
		sh.shopify("/products/"+h, shopifyPage)
	}
	sh.handle("/products/off.json", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.test/products/off.json", http.StatusFound)
	})
	sh.handle("/products/moved.json", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/products/notebook.json", http.StatusMovedPermanently)
	})
	sh.json("/products/notebook.json", shopifyCatalog)
	sh.html("/products/html.json", "<html></html>")
	// Shopify's JSON exactly, but said to be a page: only application/json is read.
	sh.html("/products/typed.json", shopifyCatalog)
	sh.json("/products/big.json", `{"product":{"title":"`+strings.Repeat("x", browser.MaxCatalog)+`"}}`)
	sh.json("/products/closed.json", shopifyCatalog)
	l, _ := plainLocal(t, sh, "shop.test", "elsewhere.test")
	sites := []string{"shop.test", "elsewhere.test"}
	for _, c := range []struct{ path, code string }{
		{"/products/off", browser.CodeCatalogNone},
		{"/products/gone", browser.CodeCatalogStatus},
		{"/products/html", browser.CodeCatalogNotJSON},
		{"/products/typed", browser.CodeCatalogNotJSON},
		{"/products/big", browser.CodeCatalogTooBig},
		{"/products/closed", browser.CodePlainRobots},
	} {
		if _, err := catalogRead(t, l, sites, "https://shop.test"+c.path+"?variant=22"); plainCode(err) != c.code {
			t.Errorf("%s: %v, want %s", c.path, err, c.code)
		}
	}
	p, err := catalogRead(t, l, sites, "https://shop.test/products/moved?variant=22")
	if err != nil {
		t.Fatal(err)
	}
	if pr, why := browser.CheckProduct(p.Product); why != "" || pr.Name != "Notebook - Large" {
		t.Fatalf("a redirect on the origin: %+v (%s)", pr, why)
	}
	for _, p := range paths(sh) {
		if strings.HasPrefix(p, "elsewhere.test") || strings.HasSuffix(p, "/products/closed.json") {
			t.Fatalf("a refused catalog request was sent: %s", p)
		}
	}
}

// The currency is the page's own: with none stated, or two, the product has
// no price, never one guessed.
func TestACatalogReadTakesTheCurrencyOnlyFromThePage(t *testing.T) {
	sh := newPlainShop(t)
	sh.shopify("/products/none", `<html><head></head><body></body></html>`)
	sh.shopify("/products/two", `<html><head><meta property="og:price:currency" content="USD">
<script type="application/ld+json">{"@type":"Product","name":"N","offers":{"price":"1","priceCurrency":"EUR"}}</script></head></html>`)
	sh.shopify("/products/meta", `<html><head><meta property="og:price:currency" content="GBP"></head></html>`)
	for _, h := range []string{"none", "two", "meta"} {
		sh.json("/products/"+h+".json", shopifyCatalog)
	}
	l, _ := plainLocal(t, sh)
	for h, want := range map[string]string{"none": "", "two": "", "meta": "GBP"} {
		p, err := catalogRead(t, l, []string{"shop.test"}, "https://shop.test/products/"+h+"?variant=22")
		if err != nil {
			t.Fatal(err)
		}
		pr, why := browser.CheckProduct(p.Product)
		if why != "" || (want == "" && pr.Price != nil) || (want != "" && (pr.Price == nil || pr.Price.Currency != want)) {
			t.Fatalf("%s: %+v (%s), want currency %q", h, pr, why, want)
		}
	}
}

// A catalog read is a plain read: a browser session can't ask for one.
func TestACatalogReadIsOnlyAPlainOne(t *testing.T) {
	sh := newPlainShop(t)
	l, _ := plainLocal(t, sh)
	if _, err := l.Start(context.Background(), browser.Start{Grant: "grt_test", Sites: []string{"shop.test"}, Catalog: true}); err == nil {
		t.Fatal("a browser session started with a catalog read")
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
