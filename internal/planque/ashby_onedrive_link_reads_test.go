package planque

import "testing"

// Ashby's AI Notetaker transcript read answers a pre-signed URL to the
// transcript (no sign-in, 5 minutes), and its synchronous report read answers
// a presigned S3 URL to the report's data for the url result style and for
// any completed report over the inline cap.
func TestAnAshbyTranscriptOrReportLinkGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "ashby", "ASHBY_INFO_NOTETAKER_TRANSCRIPT", "ASHBY_SYNCHRONOUS_REPORT")
}
