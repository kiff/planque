package browser

import "regexp"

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
