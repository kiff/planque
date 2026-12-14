package planque

import "testing"

// Six deprecated or rendition downloads, each the twin of a tool KIFF's rows
// hold: held on an account without KIFF's mark and left to KIFF on a marked
// one, as each twin is.
func TestDeprecatedAndRenditionDownloadsGoOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "googledrive", "GOOGLEDRIVE_PARSE_FILE", "GOOGLEDRIVE_DOWNLOAD_FILE2", "GOOGLEDRIVE_DOWNLOAD_FILE", "GOOGLEDRIVE_DOWNLOAD_FILE_OPERATION")
	heldOnlyWhereKIFFAsks(t, "googlesuper", "GOOGLESUPER_PARSE_FILE", "GOOGLESUPER_DOWNLOAD_FILE2", "GOOGLESUPER_PRESENTATIONS_PAGES_GET_THUMBNAIL",
		"GOOGLESUPER_DOWNLOAD_FILE", "GOOGLESUPER_DOWNLOAD_FILE_OPERATION", "GOOGLESUPER_GET_PAGE_THUMBNAIL2")
	heldOnlyWhereKIFFAsks(t, "salesforce", "SALESFORCE_DOWNLOAD_FILE_RENDITION", "SALESFORCE_DOWNLOAD_ATTACHMENT_BODY")
}
