package browser

import (
	"encoding/json"
	"testing"
)

// A checkout holding a delivery conflict isn't the same as one that doesn't:
// a pay never runs on it. Where the address was read isn't compared: it isn't
// what's paid, and KIFF's case keeps the checkout without it, so the case's
// checkout (purchase.CheckoutOf's fields, decoded as planque decodes a pay's
// purchase argument) is Same as the read it came from.
func TestACheckoutsAddressReadIsPartOfSame(t *testing.T) {
	included := true
	a := Checkout{Lines: []Line{{Item: "Blue pen", Quantity: 2, Price: "2.50"}}, Total: "2.50", Currency: "EUR", Tax: "0.42", TaxIncluded: &included,
		Merchant: &Merchant{Name: "Test Pens", Country: "FR"},
		Delivery: &Address{Line1: "12 rue des Lilas", PostalCode: "69003", City: "Lyon", Country: "FR"}, DeliveryFrom: "fields"}
	if !a.Same(a) {
		t.Fatal("a checkout isn't the same as itself")
	}
	b := a
	b.DeliveryFrom = "microdata"
	if !a.Same(b) {
		t.Error("the same address read from microdata: not the same")
	}
	// The case's checkout, as KIFF sends it back in a pay's purchase argument:
	// only the fields purchase.CheckoutOf writes.
	raw, _ := json.Marshal(struct {
		Lines       []Line    `json:"lines"`
		Total       string    `json:"total"`
		Currency    string    `json:"currency"`
		Tax         string    `json:"tax,omitempty"`
		TaxIncluded *bool     `json:"tax_included,omitempty"`
		Merchant    *Merchant `json:"merchant,omitempty"`
		Delivery    *Address  `json:"delivery,omitempty"`
	}{a.Lines, a.Total, a.Currency, a.Tax, a.TaxIncluded, a.Merchant, a.Delivery})
	var kiffs Checkout
	if err := json.Unmarshal(raw, &kiffs); err != nil {
		t.Fatal(err)
	}
	if !kiffs.Same(a) || !a.Same(kiffs) {
		t.Errorf("the case's checkout isn't the read it came from: %s", raw)
	}
	c := a
	c.Delivery, c.DeliveryConflict = nil, true
	d := a
	d.Delivery = nil
	if c.Same(d) || d.Same(c) {
		t.Error("a conflict, then none: the same")
	}
}
