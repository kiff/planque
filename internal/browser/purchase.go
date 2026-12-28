package browser

import (
	"regexp"
	"strings"
)

// savedTail is a saved card as a shop shows it: masking marks, then the
// card's last four digits ("•••• 4242", "**** **** 4242", "xxxx-4242",
// "…4242"). Marks and digits, never a word, so it reads the same in any
// language; a card number a page shows whole is masked to this form too
// (Mask), so it counts the same.
var savedTail = regexp.MustCompile(`(?:(?:[•*·●∙⋅xX]{2,}|…)[\s-]?){1,4}\d{4}(?:\D|$)`)

// SavedMethodShown says p shows a saved payment method: a masked card's
// last four digits in its text, a field's label or options, or a control's
// label. A shop that shows one is a session that can pay.
func SavedMethodShown(p Page) bool {
	if savedTail.MatchString(p.Text) {
		return true
	}
	for _, f := range p.Fields {
		if savedTail.MatchString(f.Label) {
			return true
		}
		for _, o := range f.Options {
			if savedTail.MatchString(o) {
				return true
			}
		}
	}
	for _, c := range p.Controls {
		if savedTail.MatchString(c.Label) {
			return true
		}
	}
	return false
}

// CanPay says p, by its structure, is a page a payment can be made from:
// a payment page (Payment), one that takes a payment (TakesPayment: a
// checkout read, a payment provider's frame, a control that places an
// order, a filled card field), or one that shows a saved payment method.
// Words are one layer of Payment, never the only one.
func CanPay(p Page) bool {
	return Payment(p) || TakesPayment(p) || SavedMethodShown(p)
}

// priceShown is an amount with its currency, by its marks: a currency
// symbol (any of Unicode's), a code such as EUR or JPY, or a unit written
// after the figure (円, 元, 원, zł, kr, Kč, Ft, lei, руб, ₽), next to a figure.
// No word for "price" or "total" is read, so a page reads the same in any
// language.
var priceShown = regexp.MustCompile(`(?:\p{Sc}|\b(?:` + isoCodes + `)\b)\s?\d|\d(?:[.,]\d+)?\s?(?:\p{Sc}|\b(?:` + isoCodes + `)\b|円|元|원|zł|kr\b|Kč|Ft\b|lei\b|руб|₽)`)

// isoCodes are the currencies a price is written in by code.
const isoCodes = `EUR|USD|GBP|CHF|SEK|NOK|DKK|PLN|CZK|HUF|RON|BGN|JPY|CNY|KRW|INR|CAD|AUD|NZD|BRL|MXN|ZAR|TRY|ILS|AED|SAR|SGD|HKD|TWD|THB|IDR|MYR|PHP|VND|RUB|UAH`

// PriceShown says p shows an amount with its currency: in its text, a
// control's label, a field's options, or a checkout or product it read.
func PriceShown(p Page) bool {
	if p.Checkout != nil {
		return true
	}
	if p.Product != nil {
		for _, o := range p.Product.Offers {
			if strings.TrimSpace(o.Price+o.Low) != "" {
				return true
			}
		}
	}
	if priceShown.MatchString(p.Title) || priceShown.MatchString(p.Text) {
		return true
	}
	for _, c := range p.Controls {
		if priceShown.MatchString(c.Label) {
			return true
		}
	}
	for _, f := range p.Fields {
		for _, o := range f.Options {
			if priceShown.MatchString(o) {
				return true
			}
		}
	}
	return false
}

// HoldsMoney says a submit, a click or Enter on p is held as money under
// the Card's limits (the purchase hold): p can pay by its structure
// (CanPay), or shows a price with its currency. Only browse_pay, or the
// owner's own hand-over, pays; a site the Card names for submit never
// lets such a step through. Words are one layer of CanPay, never needed.
func HoldsMoney(p Page) bool { return CanPay(p) || PriceShown(p) }

var orderRefRE = regexp.MustCompile(`(?i)\b(?:order|commande|bestellung|pedido|ordine)\s*(?:number|no\.?|nr\.?|n°|nº|#)?\s*[:#]?\s*([A-Z0-9][A-Z0-9-]{2,31})\b`)

// OrderRef is an order's number as a page words it, or empty: the first run
// after the word that has a digit in it. It's what's said of an order, and
// decides nothing.
func OrderRef(text string) string { return NewOrderRef("", text) }

// NewOrderRef is the first order's number in after that before doesn't hold
// anywhere, or empty: an account's page lists the older ones too.
func NewOrderRef(before, after string) string {
	for _, ref := range OrderRefs(after) {
		if !strings.Contains(before, ref) {
			return ref
		}
	}
	return ""
}

// OrderRefs are the orders' numbers in text, at most the first hundred.
func OrderRefs(text string) []string {
	var refs []string
	for _, m := range orderRefRE.FindAllStringSubmatch(text, 100) {
		if strings.ContainsAny(m[1], "0123456789") {
			refs = append(refs, m[1])
		}
	}
	return refs
}
