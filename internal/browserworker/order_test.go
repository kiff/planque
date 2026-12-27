package browserworker

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/cardfill"
)

// The whole of a purchase for somebody's own address, on the practice shop: the taf's browser types how many and where, and
// the payment's own browser, which starts with nothing of the first one's, finds the same order at the review's address, pays
// it once, and the shop names what was typed.
func TestAnOrderTypedInOneBrowserIsPaidInAnother(t *testing.T) {
	r := newPayRig(t)
	ctx := context.Background()
	w := &Local{Options: Options{AllowLocal: true}}
	sess, err := w.Start(ctx, posting(startFor(r.shop.Server), r.shop.URL, "/order"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, r.shop.URL+"/order")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range [][2]string{{"Quantity", "3"}, {"Address", "4 quai des Bateliers"}, {"Postal code", "67000"}, {"City", "Strasbourg"}} {
		field := find(p.Fields, f[0])
		if field == nil {
			t.Fatalf("no field %q: %+v", f[0], p.Fields)
		}
		if p, err = sess.Do(ctx, browser.Step{Fill: field.Ref, Value: f[1]}); err != nil {
			t.Fatal(err)
		}
	}
	if p, err = sess.Do(ctx, browser.Step{Click: find(p.Controls, "Continue to payment").Ref}); err != nil {
		t.Fatal(err)
	}
	want := browser.Address{Line1: "4 quai des Bateliers", PostalCode: "67000", City: "Strasbourg", Country: "FR"}
	if p.Checkout == nil || p.Checkout.Total != "3.75" || p.Checkout.Tax != "0.63" || len(p.Checkout.Lines) != 1 || p.Checkout.Delivery == nil || *p.Checkout.Delivery != want {
		t.Fatalf("the review: %s %+v", p.URL, p.Checkout)
	}
	job := r.job(t, strings.TrimPrefix(p.URL, r.shop.URL))
	job.Approved = *p.Checkout
	job.Delivery = cardfill.Address{Name: "Acme SAS", Line1: "9 autre rue", PostalCode: "67000", City: "Strasbourg", Country: "FR"}
	if res, _ := r.w.Pay(ctx, job); res.Outcome == "ordered" || len(r.shop.Paid) != 0 {
		t.Fatalf("paid for an address that wasn't typed: %+v", res)
	}
	job.Delivery = cardfill.Address{Name: "Acme SAS", Line1: want.Line1, PostalCode: want.PostalCode, City: want.City, Country: "FR"}
	res, err := r.w.Pay(ctx, job)
	if err != nil || res.Outcome != "ordered" || len(r.shop.Paid) != 1 {
		t.Fatalf("the payment: %+v, %v, %d paid", res, err, len(r.shop.Paid))
	}
	if p, err = sess.Open(ctx, p.URL); err != nil || !strings.Contains(p.Text, "Blue pen × 3, to 4 quai des Bateliers, 67000 Strasbourg, France") {
		t.Fatalf("the shop's word after it: %q, %v", p.Text, err)
	}
}
