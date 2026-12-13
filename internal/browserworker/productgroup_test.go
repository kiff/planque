package browserworker

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/kiff/planque/internal/browser"
)

// groupRead is the plain read of body at the page address at.
func groupRead(t *testing.T, body, at string) *browser.ProductRead {
	t.Helper()
	doc, err := html.Parse(strings.NewReader("<!doctype html><html><body>" + body + "</body></html>"))
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(at)
	if err != nil {
		t.Fatal(err)
	}
	return readProductHTML(doc, u)
}

// two is the answer for a product in two variants when the page names none.
const two = "the page states a product in 2 variants and names none: open the variant's own page"

// A product stated in its variants is read as the variant the page's address
// names, or its only one, and never as the first of several.
func TestAProductGroupIsReadAsTheVariantThePageNames(t *testing.T) {
	const shop = "https://shop.test/p/a%20group%20naming%20a%20variant"
	for _, c := range []struct {
		name, body, at        string
		product, image, brand string
		gtin                  []string
		why                   string
	}{
		{name: "the address names the blue one", body: groupPage, at: shop + "?variant=2",
			product: "Planner - Blue", image: "https://img.example/blue.jpg", brand: "Penco", gtin: []string{"96385074"}},
		{name: "an absolute variant address, written with the default port", body: strings.ReplaceAll(groupPage, `"url":"/p/`, `"url":"HTTPS://Shop.test:443/p/`), at: shop + "?variant=2",
			product: "Planner - Blue", image: "https://img.example/blue.jpg", brand: "Penco", gtin: []string{"96385074"}},
		{name: "a fragment on the page's address doesn't matter", body: groupPage, at: shop + "?variant=2#reviews",
			product: "Planner - Blue", image: "https://img.example/blue.jpg", brand: "Penco", gtin: []string{"96385074"}},
		{name: "a url comes before an @id", body: groupPage, at: "https://shop.test/p/v", why: two},
		{name: "an @id names a variant with no url, which takes the group's picture",
			body: strings.Replace(groupPage, `"url":"/p/a%20group%20naming%20a%20variant?variant=1",`, "", 1), at: "https://shop.test/p/v",
			product: "Planner - Grey", image: "https://img.example/planner.jpg", brand: "Penco", gtin: []string{"4006381333931"}},
		{name: "a campaign's keys on the page's address", body: productPages["a group opened with campaign keys"],
			at:      "https://shop.test/p/a%20group%20opened%20with%20campaign%20keys?utm_source=mail&variant=2&utm_medium=x",
			product: "Planner - Blue", image: "https://img.example/blue.jpg", brand: "Penco", gtin: []string{"96385074"}},
		{name: "a variant with no query isn't named by a page with one", at: shop + "?variant=3",
			body: strings.Replace(groupPage, "naming%20a%20variant?variant=1", "naming%20a%20variant", 1), why: two},
		{name: "a variant with no query is named by the bare address", at: shop,
			body:    strings.Replace(groupPage, "naming%20a%20variant?variant=1", "naming%20a%20variant", 1),
			product: "Planner - Grey", image: "https://img.example/planner.jpg", brand: "Penco", gtin: []string{"4006381333931"}},
		{name: "a trailing slash and an escaped character", at: "https://shop.test/p/a%20group%20naming%20a%20variant?variant=%32",
			body:    strings.Replace(groupPage, "naming%20a%20variant?variant=2", "naming%20a%20vari%61nt/?variant=2", 1),
			product: "Planner - Blue", image: "https://img.example/blue.jpg", brand: "Penco", gtin: []string{"96385074"}},
		{name: "two variants at the page's address", body: productPages["a group with two variants at one address"],
			at: "https://shop.test/p/a%20group%20with%20two%20variants%20at%20one%20address?variant=2", why: two},
		{name: "a fragment-only url names nothing", body: productPages["a group with a fragment url"],
			at: "https://shop.test/p/a%20group%20with%20a%20fragment%20url", why: two},
		{name: "a fragment-only url falls back to the @id", body: productPages["a group with a fragment url and an @id"],
			at: "https://shop.test/p/a%20group%20with%20a%20fragment%20url%20and%20an%20@id", product: "Planner - Red"},
		{name: "variants named only by fragments", body: productPages["a group named only by fragments"], at: "https://shop.test/p/x", why: two},
		{name: "the 50th of 51 variants is read", body: productPages["a group naming its 50th variant"],
			at: "https://shop.test/p/a%20group%20naming%20its%2050th%20variant?variant=50", product: "Many 50"},
		{name: "the 51st is past the 50 read, so none is", body: productPages["a group naming its 51st variant"],
			at:  "https://shop.test/p/a%20group%20naming%20its%2051st%20variant?variant=51",
			why: "the page states a product in 50 variants and names none: open the variant's own page"},
		{name: "the address names none of two", body: groupPage, at: shop,
			why: two},
		{name: "a variant's address on another host names none", body: strings.ReplaceAll(groupPage, `"url":"/p/`, `"url":"https://shop.test/p/`),
			at:  "https://other.test/p/a%20group%20naming%20a%20variant?variant=2",
			why: two},
		{name: "a group of one is its variant", body: productPages["a group of one"], at: "https://shop.test/p/one",
			product: "Notebook - Grey", brand: "Penco", gtin: []string{"4006381333931"}},
		{name: "a page that states a Product reads the Product", body: productPages["a product and a group"], at: "https://shop.test/p/both",
			product: "Single"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := groupRead(t, c.body, c.at)
			p, why := browser.CheckProduct(r)
			if why != c.why {
				t.Fatalf("why %q, want %q", why, c.why)
			}
			if c.why != "" {
				if r.Name != "" || len(r.Offers) != 0 || len(r.GTIN) != 0 {
					t.Fatalf("several variants read something: %+v", r)
				}
				return
			}
			if p.Name != c.product || r.Image != c.image || r.Brand != c.brand || !slices.Equal(r.GTIN, c.gtin) {
				t.Fatalf("read %q %q %q %v, want %q %q %q %v", p.Name, r.Image, r.Brand, r.GTIN, c.product, c.image, c.brand, c.gtin)
			}
		})
	}
}

// The variant's own price is the one read, never another variant's.
func TestAVariantsOwnPriceIsRead(t *testing.T) {
	p, why := browser.CheckProduct(groupRead(t, groupPage, "https://shop.test/p/a%20group%20naming%20a%20variant?variant=1"))
	if why != "" || p.Price == nil || p.Price.Minor != 3200 || p.Price.Currency != "USD" {
		t.Fatalf("price %+v (%s), want the grey one's 32.00 USD", p.Price, why)
	}
}
