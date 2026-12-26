package browserworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/webbotauth"
)

// A catalog read (browser.Start.Catalog): the product read from the shop's
// own public catalog, not from the page's structured data. The page's own
// answer says which platform serves it, never a list of shops, and the
// catalog's address is derived on the page's own origin, so the page can't
// send the reader to another host. The catalog's answer is read under the
// same address, robots.txt and pace checks as the page, so one crawl-delay
// spaces both (design/product-search.md §7).
//
// Shopify (the page answered "powered-by: Shopify", on a /products/<handle>
// page): its product's public JSON, /products/<handle>.json, with every
// variant's price as a decimal, its compare-at price and its barcode. The
// currency isn't in it: it's the one the page's own structured data or price
// meta states, and with none or several, the product has no price.

// shopifyProductPath is a Shopify product page's path: an optional locale
// (/en-gb), an optional collection, then /products/<handle>.
var shopifyProductPath = regexp.MustCompile(`^(/[a-zA-Z]{2}(?:-[a-zA-Z0-9]{2,4})?)?(?:/collections/[^/]+)?/products/([^/]+)/?$`)

// catalogAddress is the catalog's address for the page at u, whose answer
// had header h: on u's own origin, or nil when the page names no catalog the
// worker reads.
func catalogAddress(u *url.URL, h http.Header) *url.URL {
	if !strings.EqualFold(strings.TrimSpace(h.Get("Powered-By")), "Shopify") {
		return nil
	}
	m := shopifyProductPath.FindStringSubmatch(u.EscapedPath())
	if m == nil {
		return nil
	}
	handle, err := url.PathUnescape(m[2])
	if err != nil || handle == "" || handle == "." || handle == ".." || strings.ContainsAny(handle, "/?#\\") || strings.HasSuffix(handle, ".json") || strings.HasSuffix(handle, ".js") {
		return nil
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host, Path: m[1] + "/products/" + handle + ".json"}
}

// catalogProduct reads the product of the page at u (its answer's header h,
// its parsed HTML doc) from its shop's public catalog.
func (p *plainSession) catalogProduct(ctx context.Context, u *url.URL, h http.Header, doc *html.Node) (*browser.ProductRead, error) {
	c := catalogAddress(u, h)
	if c == nil {
		return nil, &browser.PlainReadError{Code: browser.CodeCatalogNone}
	}
	// Its own origin, by construction; checked all the same.
	if c.Scheme != u.Scheme || c.Host != u.Host {
		return nil, &browser.PlainReadError{Code: browser.CodeCatalogNone}
	}
	body, err := p.catalogGet(ctx, c)
	if err != nil {
		return nil, err
	}
	return shopifyProduct(body, u, pageCurrency(doc))
}

// catalogGet reads the catalog's answer at c: each hop under the page's
// checks (its address, robots.txt and the host's pace), a redirect followed
// only on c's own origin (one to another answers no_catalog), JSON only, at
// most browser.MaxCatalog bytes, read before anything parses it.
func (p *plainSession) catalogGet(ctx context.Context, c *url.URL) ([]byte, error) {
	origin := c.Scheme + "://" + c.Host
	for hop := 0; ; hop++ {
		if why := p.urlRefusal(c); why != "" {
			return nil, &browser.PlainReadError{Code: why}
		}
		c.Fragment, c.RawFragment = "", ""
		if why := p.resolveRefusal(ctx, c); why != "" {
			return nil, &browser.PlainReadError{Code: why}
		}
		switch p.shim.robotsAllow(ctx, c, p.shim.rest.now()) {
		case robotsRefuse:
			p.log().Info("robots.txt refused a catalog read", slog.String("host", c.Hostname()))
			return nil, &browser.PlainReadError{Code: browser.CodePlainRobots}
		case robotsClosed:
			return nil, &browser.PlainReadError{Code: browser.CodePlainPacedClosed}
		case robotsBusy:
			return nil, &browser.PacedError{RetryAfter: int(max(p.shim.paceWait.Swap(0), 1))}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.String(), nil)
		if err != nil {
			return nil, &browser.PlainReadError{Code: browser.CodeBadURL}
		}
		for k, v := range p.owner.Agent.Signer.Request(webbotauth.Authority(c.Scheme, c.Host)) {
			req.Header.Set(k, v)
		}
		req.Header.Set("User-Agent", p.ua)
		req.Header.Set("Accept", "application/json")
		res, err := (&http.Client{Transport: p.client.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
		if err != nil {
			if pe := (*browser.PlainReadError)(nil); errors.As(err, &pe) {
				return nil, pe
			}
			p.log().Info("a catalog wasn't reached", slog.String("host", c.Hostname()), logerr.Err(err))
			return nil, &browser.PlainReadError{Code: browser.CodePlainUnreachable}
		}
		if res.StatusCode >= 300 && res.StatusCode < 400 && res.Header.Get("Location") != "" {
			loc := res.Header.Get("Location")
			res.Body.Close()
			if hop+1 > browser.MaxPlainRedirects {
				return nil, &browser.PlainReadError{Code: browser.CodePlainRedirects}
			}
			next, err := c.Parse(loc)
			if err != nil {
				return nil, &browser.PlainReadError{Code: browser.CodeBadURL}
			}
			// Never off the page's origin (design/product-search.md §7, 2).
			if next.Scheme+"://"+next.Host != origin {
				p.log().Info("a catalog moved off the page's origin", slog.String("host", c.Hostname()))
				return nil, &browser.PlainReadError{Code: browser.CodeCatalogNone}
			}
			c = next
			continue
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, &browser.PlainReadError{Code: browser.CodeCatalogStatus, Status: res.StatusCode}
		}
		mt, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
		if mt != "application/json" {
			return nil, &browser.PlainReadError{Code: browser.CodeCatalogNotJSON}
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, browser.MaxCatalog+1))
		if err != nil {
			return nil, &browser.PlainReadError{Code: browser.CodePlainUnreachable}
		}
		if len(body) > browser.MaxCatalog {
			return nil, &browser.PlainReadError{Code: browser.CodeCatalogTooBig}
		}
		return body, nil
	}
}

// shopifyAnswer is the part of Shopify's /products/<handle>.json read.
type shopifyAnswer struct {
	Product *struct {
		Title    string `json:"title"`
		Vendor   string `json:"vendor"`
		Variants []struct {
			ID             json.Number `json:"id"`
			Title          string      `json:"title"`
			Price          *string     `json:"price"`
			CompareAtPrice *string     `json:"compare_at_price"`
			Barcode        *string     `json:"barcode"`
			ImageID        json.Number `json:"image_id"`
		} `json:"variants"`
		Image *struct {
			Src string `json:"src"`
		} `json:"image"`
		Images []struct {
			ID  json.Number `json:"id"`
			Src string      `json:"src"`
		} `json:"images"`
	} `json:"product"`
}

// shopifyProduct reads body (Shopify's product JSON) as the product of the
// page at page: the variant its address names (?variant=), or its only one.
// Several with none named give a read of no product that says how many,
// never the first. currency is the page's own, "" when it states none.
func shopifyProduct(body []byte, page *url.URL, currency string) (*browser.ProductRead, error) {
	var a shopifyAnswer
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&a); err != nil || a.Product == nil {
		return nil, &browser.PlainReadError{Code: browser.CodeCatalogNotJSON}
	}
	pr := a.Product
	r := &browser.ProductRead{Source: "catalog"}
	if len(pr.Variants) == 0 {
		return r, nil
	}
	r.Count = 1
	i := 0
	if named := page.Query().Get("variant"); named != "" {
		i = -1
		for j, v := range pr.Variants {
			if v.ID.String() == named {
				i = j
				break
			}
		}
		if i < 0 {
			// The address names a variant the catalog doesn't have.
			r.Count = 0
			return r, nil
		}
	} else if len(pr.Variants) > 1 {
		r.Variants = len(pr.Variants)
		return r, nil
	}
	v := pr.Variants[i]
	r.Name = pr.Title
	if t := strings.TrimSpace(v.Title); t != "" && t != "Default Title" {
		r.Name += " - " + t
	}
	r.Brand = pr.Vendor
	if v.Barcode != nil && strings.TrimSpace(*v.Barcode) != "" {
		r.GTIN = []string{strings.TrimSpace(*v.Barcode)}
	}
	if pr.Image != nil {
		r.Image = pr.Image.Src
	}
	for _, im := range pr.Images {
		if v.ImageID.String() != "" && im.ID.String() == v.ImageID.String() {
			r.Image = im.Src
		}
	}
	if strings.HasPrefix(r.Image, "//") {
		r.Image = "https:" + r.Image
	}
	if v.Price != nil && currency != "" {
		o := browser.OfferRead{Price: *v.Price, Currency: currency}
		if v.CompareAtPrice != nil && *v.CompareAtPrice != "" {
			o.Was = &browser.PriceRead{Price: *v.CompareAtPrice, Currency: currency}
		}
		r.Offers = []browser.OfferRead{o}
	}
	return r, nil
}

// pageCurrency is the one currency the page's own structured data states
// (every priceCurrency in its JSON-LD, and its og:price:currency or
// product:price:currency meta): "" when it states none, or more than one.
func pageCurrency(doc *html.Node) string {
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if len(s) == 3 && strings.ToUpper(s) == s {
			seen[s] = true
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				if k == "priceCurrency" {
					if s, ok := e.(string); ok {
						add(s)
					}
					continue
				}
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	for _, el := range elements(doc) {
		switch el.Data {
		case "script":
			if strings.EqualFold(strings.TrimSpace(attrOf(el, "type")), "application/ld+json") {
				for _, o := range ldObjects(textContent(el)) {
					walk(o)
				}
			}
		case "meta":
			switch attrOf(el, "property") {
			case "og:price:currency", "product:price:currency":
				add(attrOf(el, "content"))
			}
		}
	}
	if len(seen) != 1 {
		return ""
	}
	for c := range seen {
		return c
	}
	return ""
}
