package planque

import "testing"

// Each tool below answers with a file, which the connection service stages and
// answers as a presigned link that opens with no sign-in (stagedFile). planque
// serves each as a read, so on an account without KIFF's mark it goes with no
// hold, while its twins DROPBOX_DOWNLOAD_ZIP and ONE_DRIVE_DOWNLOAD_ITEM_THUMBNAIL
// are held. In Dropbox's API spec each Dropbox route here is a content-host
// "download" route: its answer is the file itself.

func TestADropboxReadFileIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "dropbox", "DROPBOX_READ_FILE", stagedFile, "x-amz-signature")
}

func TestADropboxThumbnailIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "dropbox", "DROPBOX_GET_THUMBNAIL", stagedFile, "x-amz-signature")
}

func TestADropboxThumbnailV2IsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "dropbox", "DROPBOX_GET_THUMBNAIL_V2", stagedFile, "x-amz-signature")
}

func TestADropboxFilePreviewIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "dropbox", "DROPBOX_GET_FILE_PREVIEW", stagedFile, "x-amz-signature")
}

// The file behind a shared link, which may be team-only or take a password:
// staged, it opens for anyone holding the presigned link.
func TestADropboxSharedLinkFileIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "dropbox", "DROPBOX_GET_SHARED_LINK_FILE", stagedFile, "x-amz-signature")
}

// Docs' PDF export, "for download or distribution" (the tool's own words):
// planque's guide lacks it, so it is taken as the connection service marks it,
// read-only.
func TestAGoogleDocsPDFExportIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "googledocs", "GOOGLEDOCS_EXPORT_DOCUMENT_AS_PDF", stagedFile, "x-amz-signature")
}

// Drive's export of a Google Workspace file answers the exported file. Like
// the Docs export above it is a reviewed read (TestAReadNamedForAnExportOrAWebhookIsHeld),
// so the export name rule doesn't hold it; Google Super's exports, with no
// reviewed read, are held.
func TestADriveWorkspaceExportIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "googledrive", "GOOGLEDRIVE_EXPORT_GOOGLE_WORKSPACE_FILE", stagedFile, "x-amz-signature")
}
