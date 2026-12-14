package planque

import "testing"

// A file the connection service stages answers as a presigned link that opens
// with no sign-in. Each tool below is the twin of one planque already holds
// without KIFF's mark (GOOGLEDRIVE_DOWNLOAD_FILE, GOOGLEDRIVE_DOWNLOAD_FILE_OPERATION,
// their Google Super twins, GOOGLESUPER_GET_PAGE_THUMBNAIL2 and
// SALESFORCE_DOWNLOAD_ATTACHMENT_BODY), so each is held or answers no link.
const stagedFile = `{"data":{"file":{"name":"a.pdf","mimetype":"application/pdf","s3url":"https://temp.example-bucket.s3.amazonaws.com/a.pdf?X-Amz-Signature=abc"}},"successful":true}`

func TestADriveParseFileIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "googledrive", "GOOGLEDRIVE_PARSE_FILE", stagedFile, "x-amz-signature")
}

func TestADriveDownloadFile2IsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "googledrive", "GOOGLEDRIVE_DOWNLOAD_FILE2", stagedFile, "x-amz-signature")
}

func TestAGoogleSuperParseFileIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "googlesuper", "GOOGLESUPER_PARSE_FILE", stagedFile, "x-amz-signature")
}

func TestAGoogleSuperDownloadFile2IsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "googlesuper", "GOOGLESUPER_DOWNLOAD_FILE2", stagedFile, "x-amz-signature")
}

// The deprecated page thumbnail returns "a thumbnail image URL" (the tool's
// own description): Slides' contentUrl, which opens with no sign-in.
func TestAGoogleSuperDeprecatedPageThumbnailIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "googlesuper", "GOOGLESUPER_PRESENTATIONS_PAGES_GET_THUMBNAIL",
		`{"data":{"contentUrl":"https://lh7-rt.googleusercontent.com/slidesz/AGV_vU-thumb=s1600","width":1600,"height":900},"successful":true}`,
		"googleusercontent.com")
}

func TestASalesforceFileRenditionIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "salesforce", "SALESFORCE_DOWNLOAD_FILE_RENDITION", stagedFile, "x-amz-signature")
}
