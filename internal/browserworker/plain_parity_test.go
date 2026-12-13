package browserworker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// productPages are product pages as shops serve them, each with no script
// that runs: the browser's read (page.js) and the plain read must state the
// same product from each, or none from both.
var productPages = map[string]string{
	"offer": `<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Blue pen","image":["https://img.example/pen.jpg"],
"gtin13":"4006381333931","mpn":"BP-1","brand":{"@type":"Brand","name":"Penco"},
"offers":{"@type":"Offer","price":2.5,"priceCurrency":"EUR","seller":{"@type":"Organization","name":"Shop"},
"priceSpecification":[{"@type":"UnitPriceSpecification","priceType":"https://schema.org/StrikethroughPrice","price":"3.10","priceCurrency":"EUR"}],
"shippingDetails":{"@type":"OfferShippingDetails","shippingRate":{"value":0,"currency":"EUR"},"deliveryTime":{"handlingTime":{"minValue":0,"maxValue":1,"unitCode":"DAY"},"transitTime":{"minValue":1,"maxValue":3,"unitCode":"DAY"}}},
"hasMerchantReturnPolicy":{"returnPolicyCategory":"https://schema.org/MerchantReturnFiniteReturnWindow","merchantReturnDays":30,"returnFees":"https://schema.org/FreeReturn"}}}</script><h1>Blue pen</h1>`,
	"graph": `<script type="application/ld+json">{"@graph":[{"@type":"WebPage","mainEntity":{"@type":["Product","Thing"],"name":"TV 55","offers":[{"@type":"AggregateOffer","lowPrice":"379.00","priceCurrency":"EUR"}]}},{"@type":"Organization","name":"Shop"}]}</script>`,
	"two":   `<script type="application/ld+json">[{"@type":"Product","name":"A"},{"@type":"schema:Product","name":"B"}]</script>`,
	"bad json, then microdata": `<script type="application/ld+json">{"@type":"Product",}</script>
<div itemscope itemtype="https://schema.org/Product"><span itemprop="name">Lamp</span><meta itemprop="gtin" content="96385074"><span itemprop="mpn">L-9</span>
<div itemprop="brand" itemscope itemtype="https://schema.org/Brand"><span itemprop="name">Lumo</span></div>
<div itemprop="offers" itemscope itemtype="https://schema.org/Offer"><meta itemprop="price" content="19.90"><meta itemprop="priceCurrency" content="EUR">
<div itemprop="seller" itemscope itemtype="https://schema.org/Organization"><span itemprop="name">Shop</span></div></div>
<div itemscope itemtype="https://schema.org/Review"><span itemprop="name">not the product's name</span></div></div>`,
	"hidden in a template and a comment": `<template><script type="application/ld+json">{"@type":"Product","name":"Hidden"}</script></template>
<!-- <script type="application/ld+json">{"@type":"Product","name":"Commented"}</script> -->`,
	"in noscript":               `<noscript><script type="application/ld+json">{"@type":"Product","name":"Noscript"}</script></noscript>`,
	"a graph that isn't a list": `<script type="application/ld+json">{"@graph":{"@type":"Product","name":"Odd"}}</script>`,
	"none":                      `<h1>Just a page</h1>`,
	// A product stated in its variants (Shopify's ProductGroup), each with
	// its own address: the page's address names one (productQueries), or
	// none, or the group has only one.
	"a group naming a variant": groupPage,
	"a group naming none":      groupPage,
	"a group of one": `<script type="application/ld+json">{"@context":"https://schema.org/","@type":"ProductGroup","name":"Notebook",
"brand":{"@type":"Brand","name":"Penco"},"hasVariant":[{"@type":"Product","name":"Notebook - Grey","sku":"NB-G","gtin13":"4006381333931",
"offers":{"@type":"Offer","price":"24.00","priceCurrency":"USD"}}]}</script>`,
	"a group opened with campaign keys": groupAt("a%20group%20opened%20with%20campaign%20keys", "", ""),
	"a group with a trailing slash":     strings.ReplaceAll(groupAt("a%20group%20with%20a%20trailing%20slash", "", ""), "slash?variant=", "slash/?variant="),
	"a group with two variants at one address": strings.ReplaceAll(groupAt("a%20group%20with%20two%20variants%20at%20one%20address", "", ""),
		"?variant=1", "?variant=2"),
	"a group with a fragment url": `<script type="application/ld+json">{"@type":"ProductGroup","name":"Planner","hasVariant":[
{"@type":"Product","url":"#red","name":"Planner - Red"},{"@type":"Product","url":"/p/a%20group%20with%20a%20fragment%20url?variant=2","name":"Planner - Blue"}]}</script>`,
	"a group with a fragment url and an @id": `<script type="application/ld+json">{"@type":"ProductGroup","name":"Planner","hasVariant":[
{"@type":"Product","url":"#red","@id":"/p/a%20group%20with%20a%20fragment%20url%20and%20an%20@id","name":"Planner - Red"},{"@type":"Product","url":"/p/x?variant=2","name":"Planner - Blue"}]}</script>`,
	"a group named only by fragments": `<script type="application/ld+json">{"@type":"ProductGroup","name":"Planner","hasVariant":[
{"@type":"Product","@id":"#variant-1","name":"Planner - Grey"},{"@type":"Product","@id":"#variant-2","name":"Planner - Blue"}]}</script>`,
	"a group naming its 51st variant": manyVariants("a%20group%20naming%20its%2051st%20variant", 51),
	"a group naming its 50th variant": manyVariants("a%20group%20naming%20its%2050th%20variant", 51),
	"a product and a group": `<script type="application/ld+json">[{"@type":"Product","name":"Single"},{"@type":"ProductGroup","name":"Group",
"hasVariant":[{"@type":"Product","name":"G1"},{"@type":"Product","name":"G2"}]}]</script>`,
}

// groupPage is a product stated in two variants, Shopify's way: no brand on
// the variants, each variant's address on the page's own path.
var groupPage = groupAt("a%20group%20naming%20a%20variant", "", "")

// groupAt is groupPage on the page path p (as escaped in an address), the
// grey variant's address ending in grey and the blue one's in blue after
// "?variant=1" and "?variant=2".
func groupAt(p, grey, blue string) string {
	return `<script type="application/ld+json">{"@context":"https://schema.org/","@type":"ProductGroup","name":"Planner",
"image":["https://img.example/planner.jpg"],"brand":{"@type":"Brand","name":"Penco"},"productGroupID":"77",
"hasVariant":[
{"@type":"Product","@id":"/p/v#variant","name":"Planner - Grey","url":"/p/` + p + `?variant=1` + grey + `","gtin13":"4006381333931","sku":"PL-G",
"offers":{"@type":"Offer","price":"32.00","priceCurrency":"USD"}},
{"@type":"Product","name":"Planner - Blue","url":"/p/` + p + `?variant=2` + blue + `","gtin13":"96385074","sku":"PL-B",
"image":"https://img.example/blue.jpg","offers":{"@type":"Offer","price":"34.00","priceCurrency":"USD"}}]}</script>`
}

// manyVariants is a group of n variants, each at its own "?variant=",
// on the page path p.
func manyVariants(p string, n int) string {
	var b strings.Builder
	b.WriteString(`<script type="application/ld+json">{"@type":"ProductGroup","name":"Many","hasVariant":[`)
	for i := 1; i <= n; i++ {
		if i > 1 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"@type":"Product","name":"Many %d","url":"/p/%s?variant=%d"}`, i, p, i)
	}
	b.WriteString(`]}</script>`)
	return b.String()
}

// productQueries are the addresses' queries, where a page's address names
// a variant.
var productQueries = map[string]string{
	"a group naming a variant":                 "?variant=2",
	"a group opened with campaign keys":        "?utm_source=mail&variant=2",
	"a group with a trailing slash":            "?variant=2",
	"a group with two variants at one address": "?variant=2",
	"a group naming its 51st variant":          "?variant=51",
	"a group naming its 50th variant":          "?variant=50",
}

// The browser's read and the plain read state the same product, field for
// field, on every page above.
func TestThePlainReadAndTheBrowserReadTheSameProduct(t *testing.T) {
	w := worker(t)
	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/p/")
		body, ok := productPages[name]
		if r.URL.Path == "/robots.txt" {
			_, _ = rw.Write([]byte("User-agent: *\nAllow: /\n"))
			return
		}
		if !ok {
			http.NotFound(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = rw.Write([]byte("<!doctype html><html><head><title>p</title></head><body>" + body + "</body></html>"))
	})
	plain := httptest.NewTLSServer(h)
	defer plain.Close()
	page := httptest.NewServer(h)
	defer page.Close()
	sh := &plainShop{srv: plain}
	l, _ := plainLocal(t, sh)
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(page))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	for name := range productPages {
		path := "/p/" + strings.ReplaceAll(name, " ", "%20") + productQueries[name]
		bp, err := sess.Open(ctx, page.URL+path)
		if err != nil {
			t.Fatalf("%s: the browser: %v", name, err)
		}
		pp, err := plainRead(t, l, []string{"shop.test"}, "https://shop.test"+path)
		if err != nil {
			t.Fatalf("%s: the plain read: %v", name, err)
		}
		if got, want := readJSON(pp.Product), readJSON(bp.Product); got != want {
			t.Errorf("%s:\n plain   %s\n browser %s", name, got, want)
		}
	}
}

// readJSON is a product read as JSON, an empty list and none alike.
func readJSON(r *browser.ProductRead) string {
	if r == nil {
		return "null"
	}
	c := *r
	if len(c.Returns) == 0 {
		c.Returns = nil
	}
	if len(c.Offers) == 0 {
		c.Offers = nil
	}
	for i := range c.Offers {
		if len(c.Offers[i].Shipping) == 0 {
			c.Offers[i].Shipping = nil
		}
		if len(c.Offers[i].Returns) == 0 {
			c.Offers[i].Returns = nil
		}
	}
	if len(c.GTIN) == 0 {
		c.GTIN = nil
	}
	b, _ := json.Marshal(c)
	return string(b)
}
