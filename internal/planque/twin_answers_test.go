package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Batch 67: reads planque marks read-only that answer what a held twin
// answers, or a sharing link. On an account without KIFF's mark nothing asks
// for them, so planque should hold them, read-only or not.
func heldWithoutKIFFsMark(t *testing.T, toolkit, slug, hands string) {
	t.Helper()
	for _, ro := range []bool{false, true} {
		tool := connector.Tool{Toolkit: toolkit, Slug: slug, ReadOnly: ro}
		if !(&Server{}).managedUnproved("ten_floor", &tool) {
			t.Errorf("%s (read-only %v): sent with no hold on an account without KIFF's mark, and it answers %s", slug, ro, hands)
		}
	}
}

func TestATeamsProfilePhotoDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	heldWithoutKIFFsMark(t, "microsoft-teams", "MICROSOFT_TEAMS_GET_MY_PROFILE_PHOTO", "a staged file's link")
}

func TestAZohoBooksDocumentDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	heldWithoutKIFFsMark(t, "zoho-books", "ZOHO_BOOKS_GET_DOCUMENT", "a staged file's link")
}

func TestAZohoBooksExpenseReceiptDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	heldWithoutKIFFsMark(t, "zoho-books", "ZOHO_BOOKS_GET_EXPENSE_RECEIPT", "a staged file's link")
}

func TestACalStripeConnectInfoReadIsHeldWithoutKIFFsMark(t *testing.T) {
	heldWithoutKIFFsMark(t, "cal", "CAL_GET_STRIPE_CONNECT_INFO", "a Stripe Connect authorization URL")
}

func TestADropboxFileRequestReadIsHeldWithoutKIFFsMark(t *testing.T) {
	heldWithoutKIFFsMark(t, "dropbox", "DROPBOX_GET_FILE_REQUEST", "a file request's upload link")
}

func TestADropboxFileRequestListIsHeldWithoutKIFFsMark(t *testing.T) {
	heldWithoutKIFFsMark(t, "dropbox", "DROPBOX_LIST_FILE_REQUESTS", "file requests' upload links")
}

func TestADropboxFileRequestListContinueIsHeldWithoutKIFFsMark(t *testing.T) {
	heldWithoutKIFFsMark(t, "dropbox", "DROPBOX_LIST_FILE_REQUESTS_CONTINUE", "file requests' upload links")
}

func TestAnExcelWorkbookPermissionListIsHeldWithoutKIFFsMark(t *testing.T) {
	heldWithoutKIFFsMark(t, "excel", "EXCEL_LIST_WORKBOOK_PERMISSIONS", "sharing links' webUrl")
}
