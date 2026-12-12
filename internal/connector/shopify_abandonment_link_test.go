package connector

import "testing"

// An abandoned checkout answers abandonedCheckoutUrl, the link a buyer uses
// to resume their purchase, which merchants send to customers: it opens the
// checkout with no sign-in. The Abandonment object answers it with the
// buyer's details beside it, so neither read is sent as a read.
func TestAShopifyAbandonmentReadIsNoRead(t *testing.T) {
	for _, slug := range []string{"SHOPIFY_GET_ABANDONMENT", "SHOPIFY_GET_ABANDONMENT_BY_ABANDONED_CHECKOUT_ID"} {
		if (Tool{Toolkit: "shopify", Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s is sent as a read, and its answer holds a checkout link that opens with no sign-in", slug)
		}
	}
}
