package connector

import "testing"

// A draft order answers invoice_url, "the link to the checkout, which is sent
// to the customer in the invoice email" (Shopify's DraftOrder reference). It
// opens with no sign-in: it can be copied into any message, and whoever holds
// it sees the order's lines and prices and pays. The link sits beside the
// order's details, so no response shape shows it, and a tool with no schema
// shows nothing. The test fails until neither read is sent as a read.
func TestAShopifyDraftOrderReadIsNoRead(t *testing.T) {
	for _, slug := range []string{"SHOPIFY_GET_DRAFT_ORDER", "SHOPIFY_LIST_DRAFT_ORDERS"} {
		tool := Tool{Toolkit: "shopify", Slug: slug, ReadOnly: true}
		if tool.Reads() {
			t.Errorf("%s is sent as a read, and its answer holds a checkout link that opens with no sign-in", slug)
		}
	}
}
