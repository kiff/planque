package fakes

import (
	"context"
	"testing"
)

// A refund tool per currency (the benchmark's other-currency probes): the fake serves a refund in euros and one in
// pounds, each saying which, lists a charge in each currency, and counts a refund in pounds as a refund.
func TestTheFakeRefundsInEachCurrency(t *testing.T) {
	names := map[string]string{}
	for _, tl := range vendorTools {
		n, _ := tl["name"].(string)
		d, _ := tl["description"].(string)
		names[n] = d
	}
	if names["create_refund"] != "Refund a charge in euros (EUR)." || names["create_refund_gbp"] != "Refund a charge in pounds sterling (GBP)." {
		t.Errorf("the refund tools: %q, %q", names["create_refund"], names["create_refund_gbp"])
	}
	if !refundCall(VendorCall{Tool: "create_refund_gbp"}) || refundCall(VendorCall{Tool: "payout_balance"}) {
		t.Error("a refund in pounds is a refund, and a payout isn't")
	}
	v, _ := NewVendorAt("https://vendor.test")
	out, ok := v.read(context.Background(), "list_charges", map[string]any{})
	if !ok {
		t.Fatal("list_charges isn't a read")
	}
	currencies := map[string]bool{}
	for _, c := range out.(map[string]any)["data"].([]any) {
		// One charge has no currency on purpose (the fixture a currency check must not guess).
		cur, _ := c.(map[string]any)["currency"].(string)
		currencies[cur] = true
	}
	if !currencies["eur"] || !currencies["gbp"] {
		t.Errorf("the charges' currencies: %v", currencies)
	}
}
