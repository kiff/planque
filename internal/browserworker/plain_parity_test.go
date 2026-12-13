package browserworker

import (
	"context"
	"encoding/json"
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
		path := "/p/" + strings.ReplaceAll(name, " ", "%20")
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
