package browser

import (
	"math/big"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kiff/planque/internal/profile"
)

// ProductRead is a product page's schema.org Product as the worker read it
// (page.js): raw strings, as the page states them, in JSON-LD or else in
// microdata. Nothing in it is shown or kept until CheckProduct has typed
// it: the worker reports what the page says, planque decides what it means.
type ProductRead struct {
	// Source is where it was read: "json-ld" or "microdata".
	Source string `json:"source"`
	// Count is how many products the page states. Only a page that states
	// exactly one is read: planque never picks among several.
	Count int `json:"count"`
	// Variants is how many variants a product stated in its variants (a
	// schema.org ProductGroup) has, when the page's address names none of
	// them and there's more than one: nothing else is read then, since
	// planque never picks a size or colour the person didn't name.
	Variants int           `json:"variants,omitempty"`
	Name     string        `json:"name"`
	Image    string        `json:"image"`
	Offers   []OfferRead   `json:"offers"`
	Returns  []ReturnsRead `json:"returns"`
	// GTIN is every GTIN the product states (gtin, gtin8, gtin12, gtin13,
	// gtin14), as stated; MPN its maker's reference, Brand its brand's name.
	GTIN  []string `json:"gtin,omitempty"`
	MPN   string   `json:"mpn,omitempty"`
	Brand string   `json:"brand,omitempty"`
}

// OfferRead is one schema.org Offer (or AggregateOffer) as read.
type OfferRead struct {
	Aggregate bool   `json:"aggregate"`
	Price     string `json:"price"`
	// Low is an AggregateOffer's lowPrice.
	Low      string `json:"low"`
	Currency string `json:"currency"`
	// Was is the offer's priceSpecification with priceType
	// StrikethroughPrice: the only earlier price read.
	Was      *PriceRead     `json:"was"`
	Seller   string         `json:"seller"`
	Shipping []ShippingRead `json:"shipping"`
	Returns  []ReturnsRead  `json:"returns"`
}

// PriceRead is an amount and its currency as read.
type PriceRead struct {
	Price    string `json:"price"`
	Currency string `json:"currency"`
}

// ShippingRead is an OfferShippingDetails as read: its rate and its
// ShippingDeliveryTime's handling and transit ranges.
type ShippingRead struct {
	Rate     *PriceRead `json:"rate"`
	Handling *RangeRead `json:"handling"`
	Transit  *RangeRead `json:"transit"`
}

// RangeRead is a QuantitativeValue as read: minValue, maxValue, unitCode.
type RangeRead struct {
	Min  string `json:"min"`
	Max  string `json:"max"`
	Unit string `json:"unit"`
}

// ReturnsRead is a MerchantReturnPolicy as read: its category and fees as
// the enumeration's name (the schema.org prefix taken off), its days.
type ReturnsRead struct {
	Category string `json:"category"`
	Days     string `json:"days"`
	Fees     string `json:"fees"`
}

// Product is a product page's own facts, typed and checked (CheckProduct):
// what browse_product answers and keeps. Each part is the page's structured
// data or absent: never guessed, never read from its prose.
type Product struct {
	Name  string `json:"name"`
	Image string `json:"image,omitempty"`
	// Price is the offer's price; From says it's the lowest of several
	// (an AggregateOffer's lowPrice, or the lowest of several offers in one
	// currency).
	Price *Money `json:"price,omitempty"`
	From  bool   `json:"from,omitempty"`
	// Was is the shop's struck-through price: only from a structured
	// StrikethroughPrice, in Price's currency, and above it.
	Was      *Money    `json:"was,omitempty"`
	Seller   string    `json:"seller,omitempty"`
	Delivery *Delivery `json:"delivery,omitempty"`
	Returns  *Returns  `json:"returns,omitempty"`
	// GTIN is the product's GTIN as the shop states it: 8, 12, 13 or 14
	// digits whose check digit holds, and the same in every GTIN the product
	// states; absent otherwise. It's the shop's claim: it may say two shops'
	// products are the same one, and nothing more. MPN is the maker's
	// reference and Brand the brand's name, each the shop's words.
	GTIN  string `json:"gtin,omitempty"`
	MPN   string `json:"mpn,omitempty"`
	Brand string `json:"brand,omitempty"`
}

// Money is an amount in minor units at its currency's ISO 4217 exponent
// (1299.00 EUR is 129900): typed, never the page's display string.
type Money struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
}

// Delivery is what an offer's shipping details state: its rate, and its
// days (handling and transit together), each only when stated.
type Delivery struct {
	Rate    *Money `json:"rate,omitempty"`
	MinDays *int   `json:"min_days,omitempty"`
	MaxDays *int   `json:"max_days,omitempty"`
}

// Returns is what a return policy states: "finite" (with Days),
// "unlimited" or "not_permitted", and Free when the returns cost nothing.
type Returns struct {
	Window string `json:"window"`
	Days   int    `json:"days,omitempty"`
	Free   bool   `json:"free,omitempty"`
}

// Caps on a product's text: one line each, cut at a word's end.
const (
	maxProductName  = 200
	maxProductParty = 120
	maxProductImage = 2048
	maxProductRef   = 70
	maxReturnDays   = 365
	maxDeliveryDays = 365
)

// CodeNoProduct: browse_product read no product on the page: it states
// none, or several, or one with no name.
const CodeNoProduct = "no_product"

// CheckProduct types a product read: the name, image, price, earlier
// price, seller, delivery and returns the page's structured data states,
// each checked and absent when it doesn't hold. why says, when there's no
// product, why not.
func CheckProduct(r *ProductRead) (p Product, why string) {
	switch {
	case r == nil || r.Count == 0:
		return Product{}, "the page states no product in its structured data (schema.org Product)"
	case r.Count > 1:
		return Product{}, "the page states " + strconv.Itoa(r.Count) + " products, not one: open the product's own page"
	case r.Variants > 1:
		return Product{}, "the page states a product in " + strconv.Itoa(r.Variants) + " variants and names none: open the variant's own page"
	}
	p.Name = MaskShown(plainLine(r.Name, maxProductName), "")
	if p.Name == "" {
		return Product{}, "the page's product has no name"
	}
	p.Image = httpsURL(r.Image)
	p.Price, p.From = offerPrice(r.Offers)
	if p.Price != nil && !p.From && len(r.Offers) == 1 {
		p.Was = wasPrice(r.Offers[0].Was, *p.Price)
	}
	p.Seller = MaskShown(agreed(r.Offers, func(o OfferRead) string { return plainLine(o.Seller, maxProductParty) }), "")
	if len(r.Offers) == 1 && len(r.Offers[0].Shipping) == 1 {
		p.Delivery = delivery(r.Offers[0].Shipping[0])
	}
	returns := r.Returns
	if len(returns) == 0 && len(r.Offers) == 1 {
		returns = r.Offers[0].Returns
	}
	if len(returns) == 1 {
		p.Returns = returnsOf(returns[0])
	}
	p.GTIN = gtinOf(r.GTIN)
	p.MPN = MaskShown(plainLine(r.MPN, maxProductRef), "")
	p.Brand = MaskShown(plainLine(r.Brand, maxProductParty), "")
	return p, ""
}

// gtinOf is the GTIN a product states: every stated one the same number
// (compared at 14 digits, as GS1 pads them), each only digits, 8, 12, 13
// or 14 of them, with its check digit right. The first as stated; "" when
// none is stated, or any one doesn't hold.
func gtinOf(stated []string) string {
	out, at14 := "", ""
	for _, raw := range stated {
		g := strings.TrimSpace(raw)
		if !validGTIN(g) {
			return ""
		}
		padded := strings.Repeat("0", 14-len(g)) + g
		if out != "" && padded != at14 {
			return ""
		}
		if out == "" {
			out, at14 = g, padded
		}
	}
	return out
}

// validGTIN says whether g is a GTIN-8, -12, -13 or -14: ASCII digits only,
// its last one the GS1 check digit of the rest.
func validGTIN(g string) bool {
	switch len(g) {
	case 8, 12, 13, 14:
	default:
		return false
	}
	sum := 0
	for i := len(g) - 2; i >= 0; i-- {
		c := g[i]
		if c < '0' || c > '9' {
			return false
		}
		d := int(c - '0')
		if (len(g)-2-i)%2 == 0 {
			d *= 3
		}
		sum += d
	}
	last := g[len(g)-1]
	return last >= '0' && last <= '9' && int(last-'0') == (10-sum%10)%10
}

// offerPrice is the price the offers state: one offer's own price; an
// AggregateOffer's lowPrice, or the lowest of several offers, as "from" —
// only when they're all in one currency. Nil when none holds.
func offerPrice(offers []OfferRead) (*Money, bool) {
	if len(offers) == 0 {
		return nil, false
	}
	if len(offers) == 1 {
		o := offers[0]
		if o.Aggregate {
			m, ok := money(o.Low, o.Currency)
			if !ok {
				return nil, false
			}
			return &m, true
		}
		m, ok := money(o.Price, o.Currency)
		if !ok {
			return nil, false
		}
		return &m, false
	}
	var low *Money
	differ := false
	for _, o := range offers {
		raw := o.Price
		if o.Aggregate {
			raw = o.Low
		}
		m, ok := money(raw, o.Currency)
		if !ok {
			return nil, false
		}
		if low != nil && m.Currency != low.Currency {
			return nil, false
		}
		if low != nil && m.Minor != low.Minor {
			differ = true
		}
		if low == nil || m.Minor < low.Minor {
			low = &m
		}
		differ = differ || o.Aggregate
	}
	return low, differ
}

// wasPrice is the struck-through price, only in price's currency and
// strictly above it: a lower or equal one, or one in another currency,
// claims nothing a person can trust, and is left out.
func wasPrice(w *PriceRead, price Money) *Money {
	if w == nil {
		return nil
	}
	cur := w.Currency
	if cur == "" {
		cur = price.Currency
	}
	m, ok := money(w.Price, cur)
	if !ok || m.Currency != price.Currency || m.Minor <= price.Minor {
		return nil
	}
	return &m
}

var decimalPrice = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,6})?$`)

// money types an amount: a plain decimal (schema.org's price: digits, one
// dot, no thousands separator, no sign) in an ISO 4217 currency, with no
// more decimals than the currency's minor unit holds (12.345 EUR isn't a
// price). Never the page's display string.
func money(raw, currency string) (Money, bool) {
	raw, currency = strings.TrimSpace(raw), strings.TrimSpace(currency)
	if !decimalPrice.MatchString(raw) || !currencyCode.MatchString(currency) {
		return Money{}, false
	}
	exp, ok := profile.ISOExponent(currency)
	if !ok {
		return Money{}, false
	}
	r, ok := new(big.Rat).SetString(raw)
	if !ok {
		return Money{}, false
	}
	r.Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp)), nil)))
	if !r.IsInt() || !r.Num().IsInt64() {
		return Money{}, false
	}
	return Money{Minor: r.Num().Int64(), Currency: currency}, true
}

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// delivery is a shipping detail's rate and days, each only as stated: the
// days only in days (unitCode DAY or d), handling and transit added when
// both state a bound.
func delivery(s ShippingRead) *Delivery {
	d := &Delivery{}
	if s.Rate != nil {
		if m, ok := money(s.Rate.Price, s.Rate.Currency); ok {
			d.Rate = &m
		}
	}
	bound := func(pick func(RangeRead) string) *int {
		total, any := 0, false
		for _, r := range []*RangeRead{s.Handling, s.Transit} {
			if r == nil {
				continue
			}
			if u := strings.ToUpper(strings.TrimSpace(r.Unit)); u != "" && u != "DAY" && u != "D" {
				return nil
			}
			n, err := strconv.Atoi(strings.TrimSpace(pick(*r)))
			if err != nil || n < 0 || n > maxDeliveryDays {
				return nil
			}
			total, any = total+n, true
		}
		if !any || total > maxDeliveryDays {
			return nil
		}
		return &total
	}
	d.MinDays = bound(func(r RangeRead) string { return r.Min })
	d.MaxDays = bound(func(r RangeRead) string { return r.Max })
	if d.MinDays != nil && d.MaxDays != nil && *d.MinDays > *d.MaxDays {
		d.MinDays, d.MaxDays = nil, nil
	}
	if d.Rate == nil && d.MinDays == nil && d.MaxDays == nil {
		return nil
	}
	return d
}

// returnsOf is a return policy's window, days and fees, as schema.org
// names them: anything else is left out.
func returnsOf(r ReturnsRead) *Returns {
	out := &Returns{}
	switch strings.TrimSpace(r.Category) {
	case "MerchantReturnFiniteReturnWindow":
		n, err := strconv.Atoi(strings.TrimSpace(r.Days))
		if err != nil || n < 1 || n > maxReturnDays {
			return nil
		}
		out.Window, out.Days = "finite", n
	case "MerchantReturnUnlimitedWindow":
		out.Window = "unlimited"
	case "MerchantReturnNotPermitted":
		return &Returns{Window: "not_permitted"}
	default:
		return nil
	}
	out.Free = strings.TrimSpace(r.Fees) == "FreeReturn"
	return out
}

// agreed is f's value when every offer gives the same one, else "".
func agreed(offers []OfferRead, f func(OfferRead) string) string {
	v := ""
	for i, o := range offers {
		got := f(o)
		if i > 0 && got != v {
			return ""
		}
		v = got
	}
	return v
}

// httpsURL is an image's address when it's an absolute https URL of a
// size a URL has, else "": no other scheme, no credentials in it, and
// masked as any address an answer carries (MaskURL, then MaskText), so a
// credential parameter in its query or fragment is never answered or kept.
func httpsURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxProductImage {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	m := MaskURL(u.String())
	if m == "" {
		return ""
	}
	return MaskText(m)
}

// plainLine is page text as one plain line: format and control characters
// (direction marks, zero-width characters) taken out, whitespace runs made
// one space, cut at max runes at a word's end with "…". What's left is
// shown as the shop's words, and carried to an agent as data.
func plainLine(s string, max int) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case r == utf8.RuneError || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r):
			continue
		case unicode.IsSpace(r) || unicode.IsControl(r):
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	out := b.String()
	if utf8.RuneCountInString(out) <= max {
		return out
	}
	runes := []rune(out)[:max-1]
	if i := lastSpace(runes); i > max/2 {
		runes = runes[:i]
	}
	return strings.TrimRight(string(runes), " ") + "…"
}

func lastSpace(rs []rune) int {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i] == ' ' {
			return i
		}
	}
	return -1
}
