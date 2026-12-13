package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Ashby's notetaker transcript, synchronous report and file reads answer a
// presigned link (S3, or a signed URL that "expires after 5 minutes") that
// opens a candidate's transcript, a report's data or a candidate's file to
// whoever holds it. KIFF's reviewed rows hold them on every call; on an
// account without KIFF's mark, planque holds them too.
func TestAnAshbyLinkReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "ashby", "ASHBY_INFO_NOTETAKER_TRANSCRIPT", "ASHBY_SYNCHRONOUS_REPORT", "ASHBY_GET_FILE_INFO")
}

// Zoho Books' and Zoho Invoice's bulk prints, bulk PDF exports and attachment
// reads answer a file the connection service stages behind a link that opens
// it with no sign-in. Held as KIFF holds them.
func TestAZohoPrintExportOrAttachmentGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "zoho_books",
		"ZOHO_BOOKS_BULK_PRINT_INVOICES", "ZOHO_BOOKS_PRINT_BULK_ESTIMATES", "ZOHO_BOOKS_PRINT_BULK_SALES_ORDERS",
		"ZOHO_BOOKS_BULK_EXPORT_INVOICES_PDF", "ZOHO_BOOKS_EXPORT_BULK_ESTIMATES_PDF", "ZOHO_BOOKS_EXPORT_SALES_ORDERS_PDF",
		"ZOHO_BOOKS_GET_INVOICE_ATTACHMENT", "ZOHO_BOOKS_GET_BILL_ATTACHMENT", "ZOHO_BOOKS_GET_SALES_ORDER_ATTACHMENT")
	heldOnlyWhereKIFFAsks(t, "zoho_invoice",
		"ZOHO_INVOICE_PRINT_INVOICES", "ZOHO_INVOICE_PRINT_ESTIMATES", "ZOHO_INVOICE_EXPORT_INVOICES_BULK",
		"ZOHO_INVOICE_GET_INVOICE_ATTACHMENT")
}

// The eight Docs and Slides structured reads stay reads: KIFF's rows class six
// read and two irreversible without hands_out, since planque takes their
// pictures' links out (image_links.go). On an account without KIFF's mark none
// of them is held, and each one's answer is stripped.
func TestTheDocsAndSlidesReadsStayReadsWithTheirLinksTakenOut(t *testing.T) {
	const ten = "ten_floor"
	for toolkit, slugs := range imageLinkReads {
		for slug := range slugs {
			tool := connector.Tool{Toolkit: toolkit, Slug: slug, ReadOnly: true}
			if (&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s %s: held on an account without KIFF's mark, though its links are taken out", toolkit, slug)
			}
			if !stripsImageLinks(toolkit, slug) {
				t.Errorf("%s %s: its answer isn't stripped", toolkit, slug)
			}
		}
	}
}
