package browser

import "testing"

// A checkout whose address read differs only in where it came from, or in
// holding a conflict, isn't the same checkout: a pay never runs on it.
func TestACheckoutsAddressReadIsPartOfSame(t *testing.T) {
	a := Checkout{Total: "2.50", Currency: "EUR", Delivery: &Address{Line1: "12 rue des Lilas", PostalCode: "69003", City: "Lyon", Country: "FR"}, DeliveryFrom: "fields"}
	if !a.Same(a) {
		t.Fatal("a checkout isn't the same as itself")
	}
	b := a
	b.DeliveryFrom = "microdata"
	if a.Same(b) {
		t.Error("read from fields, then from microdata: the same")
	}
	c := a
	c.Delivery, c.DeliveryConflict = nil, true
	d := a
	d.Delivery = nil
	if c.Same(d) || d.Same(c) {
		t.Error("a conflict, then none: the same")
	}
}
