package connector

import "testing"

// An open Checkout Session's url is Stripe's hosted payment page: it opens
// with no sign-in, shows the amount, the line items and the customer's email,
// and takes payment. Retrieving or listing sessions answers it, beside the
// session's details with no expiry, so no response shape shows it. Its line
// items, which answer no url, stay a read.
func TestAStripeCheckoutSessionReadIsNoRead(t *testing.T) {
	for _, slug := range []string{"STRIPE_RETRIEVE_CHECKOUT_SESSION", "STRIPE_LIST_CHECKOUT_SESSIONS"} {
		if (Tool{Toolkit: "stripe", Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s is sent as a read, and its answer holds the session's payment page", slug)
		}
	}
	if !(Tool{Toolkit: "stripe", Slug: "STRIPE_GET_CHECKOUT_SESSIONS_SESSION_LINE_ITEMS", ReadOnly: true}).Reads() {
		t.Error("a session's line items answer no link, and stay a read")
	}
}
