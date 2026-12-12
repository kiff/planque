package connector

import "testing"

// A finalized invoice answers hosted_invoice_url and invoice_pdf, and a
// charge answers receipt_url (Stripe's invoice and charge references). Each
// opens with no sign-in: the hosted invoice page shows the customer's
// details and amounts and takes payment, for up to 120 days, and a receipt
// shows the charge's latest state, for 30 days. The links sit beside the
// object's details with no expiry, so no response shape shows them, and a
// tool with no schema shows nothing. The test fails until none of these
// reads is sent as a read, whatever schema the provider gives.
func TestAStripeInvoiceOrChargeReadIsNoRead(t *testing.T) {
	for _, slug := range []string{
		"STRIPE_GET_INVOICES_INVOICE", "STRIPE_LIST_INVOICES", "STRIPE_SEARCH_INVOICES",
		"STRIPE_RETRIEVE_CHARGE", "STRIPE_LIST_CHARGES", "STRIPE_SEARCH_CHARGES",
	} {
		tool := Tool{Toolkit: "stripe", Slug: slug, ReadOnly: true}
		if tool.Reads() {
			t.Errorf("%s is sent as a read, and its answer holds a link that opens with no sign-in", slug)
		}
	}
}
