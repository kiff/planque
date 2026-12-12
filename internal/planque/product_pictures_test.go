package planque

import (
	"slices"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// A product page read with PLANQUE_PICTURE_HOSTS on tells KIFF the page's
// host and the hosts the worker saw answer an image, the product image's
// host first, under the account's connector key (row 24). The taf's answer
// never carries them.
func TestAProductReadTellsKIFFThePagesImageHosts(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Product, e.s.PictureHosts = true, true
	g, _, _ := e.connectTools(browseOpen, browseProduct)
	loaded := []string{"shop.example", "cdn.example", "img.shop.example"}
	e.b.Pages = map[string]browser.Page{productPage: {URL: productPage, Title: "TV", Product: productRead(), ImageHosts: loaded}}
	out, sc := e.call(g, browseProduct, map[string]any{"url": productPage})
	if code(sc) != "" || sc["read_id"] == nil {
		t.Fatalf("read: %s", out)
	}
	told := e.kiff.PictureHostsSeen()
	if len(told) != 1 || told[0].Tenant != tenant || told[0].PageHost != "shop.example" ||
		!slices.Equal(told[0].ImageHosts, []string{"img.shop.example", "shop.example", "cdn.example"}) {
		t.Fatalf("told: %+v", told)
	}
	if _, ok := sc["image_hosts"]; ok {
		t.Errorf("the answer carries the hosts: %v", sc)
	}
	// browse_open reads the same page and tells KIFF nothing.
	e.call(g, browseOpen, map[string]any{"url": productPage})
	if n := len(e.kiff.PictureHostsSeen()); n != 1 {
		t.Errorf("browse_open told KIFF: %d", n)
	}
}

// Nothing is told with the switch off, with no product on the page, or
// with no image loaded; KIFF down leaves the read answered.
func TestPictureHostsAreToldOnlyForAProductThatLoadedImages(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Product = true
	g, _, _ := e.connectTools(browseOpen, browseProduct)
	page := browser.Page{URL: productPage, Title: "TV", Product: productRead(), ImageHosts: []string{"img.shop.example"}}
	e.b.Pages = map[string]browser.Page{productPage: page}
	if _, sc := e.call(g, browseProduct, map[string]any{"url": productPage}); sc["read_id"] == nil {
		t.Fatalf("off: %v", sc)
	}
	if n := len(e.kiff.PictureHostsSeen()); n != 0 {
		t.Fatalf("told with the switch off: %d", n)
	}
	e.s.PictureHosts = true
	several := page
	several.Product = productRead()
	several.Product.Count = 2
	e.b.Pages = map[string]browser.Page{productPage: several}
	e.call(g, browseProduct, map[string]any{"url": productPage})
	none := page
	none.ImageHosts = nil
	e.b.Pages = map[string]browser.Page{productPage: none}
	e.call(g, browseProduct, map[string]any{"url": productPage})
	if n := len(e.kiff.PictureHostsSeen()); n != 0 {
		t.Fatalf("told with no product, or no image loaded: %+v", e.kiff.PictureHostsSeen())
	}
	e.kiff.SetPictureHostsDown(true)
	e.b.Pages = map[string]browser.Page{productPage: page}
	if out, sc := e.call(g, browseProduct, map[string]any{"url": productPage}); code(sc) != "" || sc["read_id"] == nil {
		t.Fatalf("KIFF down: %s", out)
	}
}

// What KIFF is told: the product image's host first only when it loaded,
// at most 10, and nothing for a page on an address or over http.
func TestPictureHostsPutTheProductsFirstAndStopAtTen(t *testing.T) {
	many := []string{"a.example", "b.example", "c.example", "d.example", "e.example", "f.example",
		"g.example", "h.example", "i.example", "j.example", "k.example", "img.shop.example"}
	h, ok := pictureHosts("https://Shop.Example./p", many, "https://IMG.shop.example/tv.jpg")
	if !ok || h.PageHost != "shop.example" || len(h.ImageHosts) != 10 || h.ImageHosts[0] != "img.shop.example" || h.ImageHosts[9] != "i.example" {
		t.Errorf("many: %+v", h)
	}
	// An image the page names but never loaded isn't put first, nor added.
	h, _ = pictureHosts(productPage, []string{"shop.example"}, "https://elsewhere.example/tv.jpg")
	if !slices.Equal(h.ImageHosts, []string{"shop.example"}) {
		t.Errorf("unloaded image: %+v", h)
	}
	for _, u := range []string{"https://192.0.2.1/p", "https://[2001:db8::1]/p", "http://shop.example/p", "not a url"} {
		if _, ok := pictureHosts(u, []string{"shop.example"}, ""); ok {
			t.Errorf("%s: told", u)
		}
	}
	if _, ok := pictureHosts(productPage, nil, ""); ok {
		t.Errorf("no image loaded: told")
	}
}

// A blocked site (browser.AnySiteRefused: the sensitive sites the owner's
// Chrome refuses, a person's mail and files, sign-in pages, our own) is
// never told: a product page on one registers nothing, and one among the
// image hosts is dropped (row 24, condition 3).
func TestPictureHostsNeverNameABlockedSite(t *testing.T) {
	if _, ok := pictureHosts("https://shop.coinbase.com/p", []string{"img.example"}, ""); ok {
		t.Errorf("a page on a sensitive site's subdomain: told")
	}
	if _, ok := pictureHosts("https://drive.google.com/p", []string{"img.example"}, ""); ok {
		t.Errorf("a page on a person's files: told")
	}
	h, ok := pictureHosts(productPage, []string{"lh3.photos.google.com", "img.shop.example", "1password.com"}, "https://1password.com/tv.jpg")
	if !ok || !slices.Equal(h.ImageHosts, []string{"img.shop.example"}) {
		t.Errorf("listed image hosts: %+v", h)
	}
	if _, ok := pictureHosts(productPage, []string{"bitwarden.com"}, ""); ok {
		t.Errorf("only listed image hosts: told")
	}
}
