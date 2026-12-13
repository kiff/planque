package browserworker

import (
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/kiff/planque/internal/browser"
)

// readProductHTML is page.js's product read (its `product` block), on a page
// parsed as a browser parses it (golang.org/x/net/html, the HTML standard's
// tree): the same schema.org Product, in JSON-LD, else in microdata, as raw
// strings, by the same rules, so a page states the same product to the plain
// GET as to the browser. Only the page as served is read: a product a page's
// script adds isn't there (the plain GET runs none). Nil when the page
// states none. Its one difference is the one page.js can't see either: a
// template's contents, which the DOM keeps out of the document, are skipped
// here too. page is the page's own address (after its redirects), which names
// a product group's variant.
func readProductHTML(doc *html.Node, page *url.URL) *browser.ProductRead {
	els := elements(doc)
	var ld []map[string]any
	for _, el := range els {
		if el.Data != "script" || !strings.EqualFold(attrOf(el, "type"), "application/ld+json") {
			continue
		}
		ld = append(ld, ldObjects(textContent(el))...)
	}
	var found []map[string]any
	var walk func(o any, depth int)
	walk = func(o any, depth int) {
		if !truthy(o) || depth > 3 {
			return
		}
		switch v := o.(type) {
		case []any:
			for _, x := range v {
				walk(x, depth+1)
			}
		case map[string]any:
			if isType(v, "Product") {
				found = append(found, v)
				return
			}
			if truthy(v["mainEntity"]) {
				walk(v["mainEntity"], depth+1)
			}
		}
	}
	for _, o := range ld {
		walk(o, 0)
	}
	if len(found) == 0 {
		v, variants := groupVariant(ld, page)
		if variants > 0 {
			return &browser.ProductRead{Source: "json-ld", Count: 1, Variants: variants, Offers: []browser.OfferRead{}, Returns: []browser.ReturnsRead{}}
		}
		if v != nil {
			found = append(found, v)
		}
	}
	if len(found) > 0 {
		p := found[0]
		r := &browser.ProductRead{Source: "json-ld", Count: len(found), Name: jsStr(p["name"]), Image: urlOf(first(jsList(p["image"])))}
		for _, o := range jsList(p["offers"]) {
			if off, ok := offerOf(o); ok {
				r.Offers = append(r.Offers, off)
			}
		}
		if len(r.Offers) > 20 {
			r.Offers = r.Offers[:20]
		}
		r.Returns = returnsList(p["hasMerchantReturnPolicy"])
		for _, k := range gtinProps {
			for _, g := range capped(jsList(p[k]), 5) {
				if s := jsStr(g); s != "" {
					r.GTIN = append(r.GTIN, s)
				}
			}
		}
		if len(r.GTIN) > 10 {
			r.GTIN = r.GTIN[:10]
		}
		r.MPN, r.Brand = jsStr(p["mpn"]), nameOf(p["brand"])
		return r
	}
	// Microdata: each Product item's own properties, never a nested item's.
	var items []*html.Node
	for _, el := range els {
		if hasAttr(el, "itemscope") && hasAttr(el, "itemtype") && productType.MatchString(strings.TrimSpace(attrOf(el, "itemtype"))) {
			items = append(items, el)
		}
	}
	if len(items) == 0 {
		return nil
	}
	p := items[0]
	r := &browser.ProductRead{Source: "microdata", Count: len(items), Name: mdValue(firstEl(own(p, "name"))), Image: mdValue(firstEl(own(p, "image")))}
	for _, o := range own(p, "offers") {
		if !hasAttr(o, "itemscope") {
			continue
		}
		if len(r.Offers) == 20 {
			break
		}
		r.Offers = append(r.Offers, browser.OfferRead{
			Aggregate: aggregateType.MatchString(attrOf(o, "itemtype")),
			Price:     mdValue(firstEl(own(o, "price"))), Low: mdValue(firstEl(own(o, "lowPrice"))), Currency: mdValue(firstEl(own(o, "priceCurrency"))),
			Seller: sellerOf(firstEl(own(o, "seller"))),
		})
	}
	for _, k := range gtinProps {
		for i, el := range own(p, k) {
			if i == 5 {
				break
			}
			if s := mdValue(el); s != "" {
				r.GTIN = append(r.GTIN, s)
			}
		}
	}
	if len(r.GTIN) > 10 {
		r.GTIN = r.GTIN[:10]
	}
	r.MPN, r.Brand = mdValue(firstEl(own(p, "mpn"))), sellerOf(firstEl(own(p, "brand")))
	return r
}

// groupVariant is page.js's read of a product stated in its variants (a
// schema.org ProductGroup with hasVariant, as Shopify states one), when the
// page states no Product. Of the one group's first 50 variants, it's the one
// whose address is the page's own (variantNamed), else the only variant.
// That variant's own offers, GTINs and reference; its name, picture, brand
// and returns, else the group's. Several variants with none named, or more
// than one named, are never picked from: variants is their count, and
// nothing is read.
func groupVariant(ld []map[string]any, page *url.URL) (v map[string]any, variants int) {
	var groups []map[string]any
	var walk func(o any, depth int)
	walk = func(o any, depth int) {
		if !truthy(o) || depth > 3 {
			return
		}
		switch x := o.(type) {
		case []any:
			for _, y := range x {
				walk(y, depth+1)
			}
		case map[string]any:
			if isType(x, "ProductGroup") {
				groups = append(groups, x)
				return
			}
			if truthy(x["mainEntity"]) {
				walk(x["mainEntity"], depth+1)
			}
		}
	}
	for _, o := range ld {
		walk(o, 0)
	}
	if len(groups) != 1 {
		return nil, 0
	}
	g := groups[0]
	var vs []map[string]any
	for _, x := range jsList(g["hasVariant"]) {
		if m, ok := x.(map[string]any); ok && isType(m, "Product") {
			vs = append(vs, m)
		}
		if len(vs) == 50 {
			break
		}
	}
	i, several := variantNamed(vs, page)
	switch {
	case several:
		return nil, len(vs)
	case i >= 0:
		v = vs[i]
	case len(vs) == 1:
		v = vs[0]
	case len(vs) > 1:
		return nil, len(vs)
	default:
		return nil, 0
	}
	out := make(map[string]any, len(v)+4)
	for k, x := range v {
		out[k] = x
	}
	for _, k := range []string{"name", "image", "brand", "hasMerchantReturnPolicy"} {
		if x, ok := v[k]; !ok || x == nil || x == "" {
			out[k] = g[k]
		}
	}
	return out, 0
}

// variantNamed is which of vs the page's address names, -1 for none, and
// several when more than one is. A variant's address is its url, else its
// @id, each unless it's only a fragment (every fragment is the page itself). The
// page's address names a variant whose address is the same (variantAddress);
// failing that, one whose address carries a query, the same but for the
// page's own extra query keys (a page opened with a campaign's keys still
// names its variant). A variant with no query is named only exactly.
func variantNamed(vs []map[string]any, page *url.URL) (i int, several bool) {
	here, ok := variantAddressOf(page, page)
	if !ok {
		return -1, false
	}
	addrs := make([]variantAddress, len(vs))
	has := make([]bool, len(vs))
	for k, x := range vs {
		u := jsStr(x["url"])
		if strings.HasPrefix(u, "#") {
			u = ""
		}
		if u == "" {
			if id := jsStr(x["@id"]); !strings.HasPrefix(id, "#") {
				u = id
			}
		}
		if u == "" {
			continue
		}
		p, err := url.Parse(u)
		if err != nil {
			continue
		}
		addrs[k], has[k] = variantAddressOf(page, p)
	}
	for _, exact := range []bool{true, false} {
		i = -1
		for k := range vs {
			if !has[k] || !addrs[k].names(here, exact) {
				continue
			}
			if i >= 0 {
				return -1, true
			}
			i = k
		}
		if i >= 0 {
			return i, false
		}
	}
	return -1, false
}

// variantAddress is an address as a variant and the page are compared:
// scheme and host in lower case with no default port, the path decoded
// with no trailing "/", and the query's decoded keys and values, sorted.
type variantAddress struct {
	origin, path string
	query        [][2]string
}

// variantAddressOf is u, resolved against page, as compared; false when it
// has no host.
func variantAddressOf(page, u *url.URL) (variantAddress, bool) {
	r := page.ResolveReference(u)
	if r.Host == "" {
		return variantAddress{}, false
	}
	scheme, host := strings.ToLower(r.Scheme), strings.ToLower(r.Host)
	if p := r.Port(); (scheme == "https" && p == "443") || (scheme == "http" && p == "80") {
		host = strings.TrimSuffix(host, ":"+p)
	}
	a := variantAddress{origin: scheme + "://" + host, path: strings.TrimSuffix(r.Path, "/")}
	q, err := url.ParseQuery(r.RawQuery)
	if err != nil {
		return variantAddress{}, false
	}
	for k, vs := range q {
		for _, v := range vs {
			a.query = append(a.query, [2]string{k, v})
		}
	}
	slices.SortFunc(a.query, func(x, y [2]string) int {
		if c := strings.Compare(x[0], y[0]); c != 0 {
			return c
		}
		return strings.Compare(x[1], y[1])
	})
	return a, true
}

// names is whether a, a variant's address, is the page's address here:
// exactly, or (not exact) with a query of its own that the page's carries
// key for key, the page's other keys aside.
func (a variantAddress) names(here variantAddress, exact bool) bool {
	if a.origin != here.origin || a.path != here.path {
		return false
	}
	if exact {
		return slices.Equal(a.query, here.query)
	}
	if len(a.query) == 0 {
		return false
	}
	for _, kv := range a.query {
		if !slices.Contains(here.query, kv) {
			return false
		}
	}
	return true
}

// gtinProps are schema.org's GTIN properties, in page.js's order.
var gtinProps = []string{"gtin", "gtin8", "gtin12", "gtin13", "gtin14"}

var (
	productType   = regexp.MustCompile(`schema\.org/Product$`)
	aggregateType = regexp.MustCompile(`AggregateOffer$`)
	strikeType    = regexp.MustCompile(`StrikethroughPrice$`)
	schemaPrefix  = regexp.MustCompile(`^(https?://schema\.org/|schema:)`)
)

// ldObjects is one JSON-LD script's objects, as page.js takes them: the
// array, else its @graph, else itself; anything that isn't an object left
// out, and nothing when it doesn't parse or its @graph isn't an array.
func ldObjects(text string) []map[string]any {
	var j any
	if err := json.Unmarshal([]byte(text), &j); err != nil {
		return nil
	}
	var list []any
	switch v := j.(type) {
	case []any:
		list = v
	case map[string]any:
		if g := v["@graph"]; truthy(g) {
			arr, ok := g.([]any)
			if !ok {
				return nil // page.js's filter throws on a @graph that isn't an array
			}
			list = arr
		} else {
			list = []any{v}
		}
	default:
		return nil
	}
	var out []map[string]any
	for _, o := range list {
		if m, ok := o.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// offerOf is page.js's offerOf: false where it gives null.
func offerOf(v any) (browser.OfferRead, bool) {
	o, ok := v.(map[string]any)
	if !ok {
		if _, arr := v.([]any); !arr || !truthy(v) {
			return browser.OfferRead{}, false
		}
		o = map[string]any{} // an array is an object to page.js, with none of these keys
	}
	var specs []map[string]any
	for _, s := range jsList(o["priceSpecification"]) {
		if m, ok := s.(map[string]any); ok {
			specs = append(specs, m)
		}
	}
	var strike, plain map[string]any
	for _, s := range specs {
		if strike == nil && strikeType.MatchString(enumOf(s["priceType"])) {
			strike = s
		}
		if plain == nil && !truthy(s["priceType"]) {
			plain = s
		}
	}
	price := o["price"]
	if price == nil && plain != nil {
		price = plain["price"]
	}
	currency := o["priceCurrency"]
	if !truthy(currency) {
		currency = nil
		if plain != nil {
			currency = plain["priceCurrency"]
		}
	}
	off := browser.OfferRead{Aggregate: isType(o, "AggregateOffer"), Price: jsStr(price), Low: jsStr(o["lowPrice"]), Currency: jsStr(currency), Seller: nameOf(o["seller"])}
	if strike != nil {
		off.Was = &browser.PriceRead{Price: jsStr(strike["price"]), Currency: jsStr(strike["priceCurrency"])}
	}
	for _, s := range capped(jsList(o["shippingDetails"]), 5) {
		if sh, ok := shippingOf(s); ok {
			off.Shipping = append(off.Shipping, sh)
		}
	}
	off.Returns = returnsList(o["hasMerchantReturnPolicy"])
	return off, true
}

func shippingOf(v any) (browser.ShippingRead, bool) {
	if !truthy(v) || !isObject(v) {
		return browser.ShippingRead{}, false
	}
	s := asMap(v)
	var out browser.ShippingRead
	if rate := s["shippingRate"]; truthy(rate) && isObject(rate) {
		r := asMap(rate)
		price := r["value"]
		if price == nil {
			price = r["price"]
		}
		currency := r["currency"]
		if !truthy(currency) {
			currency = r["priceCurrency"]
		}
		out.Rate = &browser.PriceRead{Price: jsStr(price), Currency: jsStr(currency)}
	}
	if t := s["deliveryTime"]; truthy(t) && isObject(t) {
		tm := asMap(t)
		out.Handling, out.Transit = rangeOf(tm["handlingTime"]), rangeOf(tm["transitTime"])
	}
	return out, true
}

func rangeOf(v any) *browser.RangeRead {
	if !truthy(v) || !isObject(v) {
		return nil
	}
	q := asMap(v)
	return &browser.RangeRead{Min: jsStr(q["minValue"]), Max: jsStr(q["maxValue"]), Unit: jsStr(q["unitCode"])}
}

func returnsList(v any) []browser.ReturnsRead {
	var out []browser.ReturnsRead
	for _, r := range capped(jsList(v), 5) {
		if !truthy(r) || !isObject(r) {
			continue
		}
		m := asMap(r)
		out = append(out, browser.ReturnsRead{Category: enumOf(m["returnPolicyCategory"]), Days: jsStr(m["merchantReturnDays"]), Fees: enumOf(m["returnFees"])})
	}
	return out
}

// isType is page.js's isType: one of o's @type values, as String() gives
// it and with schema.org's prefix taken off, is t.
func isType(o map[string]any, t string) bool {
	v := o["@type"]
	if !truthy(v) {
		return false
	}
	types, ok := v.([]any)
	if !ok {
		types = []any{v}
	}
	for _, x := range types {
		if schemaPrefix.ReplaceAllLiteralString(jsString(x), "") == t {
			return true
		}
	}
	return false
}

// enumOf is page.js's enumOf: an enumeration's name, its prefix taken off.
func enumOf(v any) string {
	if truthy(v) && isObject(v) {
		m := asMap(v)
		if id := m["@id"]; truthy(id) {
			v = id
		} else {
			v = m["name"]
		}
	}
	return schemaPrefix.ReplaceAllLiteralString(jsStr(v), "")
}

// nameOf is page.js's nameOf: a string, or an object's name.
func nameOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if truthy(v) && isObject(v) {
		return jsStr(asMap(v)["name"])
	}
	return ""
}

// urlOf is page.js's urlOf: a string, or an object's url or contentUrl.
func urlOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if truthy(v) && isObject(v) {
		m := asMap(v)
		u := m["url"]
		if !truthy(u) {
			u = m["contentUrl"]
		}
		return jsStr(u)
	}
	return ""
}

// The JavaScript page.js runs on, for decoded JSON: a value is nil (null or
// undefined), a bool, a float64, a string, an []any or a map[string]any.

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case string:
		return x != ""
	}
	return true
}

func isObject(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

// asMap is an object's keys: none for an array, as page.js reads them.
func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// jsList is page.js's list: nothing for null, an array as it is, else the
// one value.
func jsList(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	}
	return []any{v}
}

func first(l []any) any {
	if len(l) == 0 {
		return nil
	}
	return l[0]
}

func capped(l []any, n int) []any {
	if len(l) > n {
		return l[:n]
	}
	return l
}

// jsStr is page.js's str: a string, or a finite number as JavaScript
// writes it; "" for anything else.
func jsStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		if !math.IsInf(x, 0) && !math.IsNaN(x) {
			return jsNumber(x)
		}
	}
	return ""
}

// jsString is JavaScript's String(v).
func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return jsNumber(x)
	case string:
		return x
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if e != nil {
				parts[i] = jsString(e)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// jsNumber is a number as JavaScript writes it: the shortest digits that
// read back as it, plainly from 1e-6 up to 1e21, else with an exponent.
func jsNumber(f float64) string {
	if f == 0 {
		return "0"
	}
	if a := math.Abs(f); a >= 1e-6 && a < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	mant, exp, _ := strings.Cut(s, "e")
	sign, digits := exp[:1], strings.TrimLeft(exp[1:], "0")
	return mant + "e" + sign + digits
}

// The DOM page.js reads, on html.Node.

// elements is every element of the document, in document order, as
// querySelectorAll finds them: a template's contents aren't in the
// document, so they're skipped.
func elements(doc *html.Node) []*html.Node {
	var out []*html.Node
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			out = append(out, c)
			if c.Data != "template" {
				walk(c)
			}
		}
	}
	walk(doc)
	return out
}

// textContent is an element's textContent: its text, a template's left out.
func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			switch {
			case c.Type == html.TextNode:
				b.WriteString(c.Data)
			case c.Type == html.ElementNode && c.Data != "template":
				walk(c)
			}
		}
	}
	walk(n)
	return b.String()
}

func attr(n *html.Node, name string) (string, bool) {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val, true
		}
	}
	return "", false
}

// attrOf is getAttribute: "" when it's absent.
func attrOf(n *html.Node, name string) string {
	v, _ := attr(n, name)
	return v
}

func hasAttr(n *html.Node, name string) bool {
	_, ok := attr(n, name)
	return ok
}

// own is page.js's own: scope's descendants that carry prop in itemprop and
// whose nearest item (their parent's closest itemscope) is scope.
func own(scope *html.Node, prop string) []*html.Node {
	var out []*html.Node
	for _, el := range elements(scope) {
		ip, ok := attr(el, "itemprop")
		if !ok || !hasToken(ip, prop) {
			continue
		}
		if closestItem(el.Parent) == scope {
			out = append(out, el)
		}
	}
	return out
}

func hasToken(list, tok string) bool {
	for _, t := range strings.FieldsFunc(list, isHTMLSpace) {
		if t == tok {
			return true
		}
	}
	return false
}

func isHTMLSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\f', '\r', '\v', '\u00a0', '\u1680', '\u2028', '\u2029', '\u202f', '\u205f', '\u3000', '\ufeff':
		return true
	}
	return r >= '\u2000' && r <= '\u200a'
}

// closestItem is closest('[itemscope]') from n: n or its nearest element
// ancestor with itemscope, nil when none.
func closestItem(n *html.Node) *html.Node {
	for ; n != nil && n.Type == html.ElementNode; n = n.Parent {
		if hasAttr(n, "itemscope") {
			return n
		}
	}
	return nil
}

func firstEl(l []*html.Node) *html.Node {
	if len(l) == 0 {
		return nil
	}
	return l[0]
}

// mdValue is page.js's value: content, else src, else href, else its text.
func mdValue(el *html.Node) string {
	if el == nil {
		return ""
	}
	for _, k := range []string{"content", "src", "href"} {
		if v := attrOf(el, k); v != "" {
			return v
		}
	}
	return textContent(el)
}

// sellerOf is page.js's sellerOf: an item's own name, else the element's
// value.
func sellerOf(el *html.Node) string {
	if el == nil {
		return ""
	}
	if hasAttr(el, "itemscope") {
		return mdValue(firstEl(own(el, "name")))
	}
	return mdValue(el)
}
