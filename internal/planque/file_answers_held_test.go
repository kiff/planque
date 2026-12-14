package planque

import "testing"

// Each of these answers a file, which the connection service stages behind a
// presigned link that opens with no sign-in: held on an account without
// KIFF's mark and left to KIFF on a marked one, as each held twin is.
// Dropbox's five are held by planque's bridge until KIFF's pinned rows hold
// them; the exports are held by their names, whatever a guide marks them.
func TestFileAnswersGoOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "dropbox", "DROPBOX_READ_FILE", "DROPBOX_GET_THUMBNAIL", "DROPBOX_GET_THUMBNAIL_V2",
		"DROPBOX_GET_FILE_PREVIEW", "DROPBOX_GET_SHARED_LINK_FILE", "DROPBOX_DOWNLOAD_ZIP")
	heldOnlyWhereKIFFAsks(t, "googledocs", "GOOGLEDOCS_EXPORT_DOCUMENT_AS_PDF")
	heldOnlyWhereKIFFAsks(t, "googledrive", "GOOGLEDRIVE_EXPORT_GOOGLE_WORKSPACE_FILE", "GOOGLEDRIVE_DOWNLOAD_FILE")
	heldOnlyWhereKIFFAsks(t, "googlesuper", "GOOGLESUPER_EXPORT_GOOGLE_WORKSPACE_FILE", "GOOGLESUPER_EXPORT_DOCUMENT_AS_PDF",
		"GOOGLESUPER_EXPORT_DRIVE_FILE", "GOOGLESUPER_EXPORT_SHEET_AS_PDF")
}
