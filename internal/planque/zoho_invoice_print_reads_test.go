package planque

import "testing"

// Zoho Invoice's bulk prints answer the invoices or estimates as one PDF,
// a file the connection service hands out as a presigned link that opens
// with no sign-in.
func TestAZohoInvoicePrintGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "zoho_invoice", "ZOHO_INVOICE_PRINT_INVOICES", "ZOHO_INVOICE_PRINT_ESTIMATES")
}
