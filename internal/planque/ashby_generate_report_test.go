package planque

import "testing"

// Ashby's generated report answers the same presigned report link as its
// synchronous read: held on an account without KIFF's mark, left to KIFF on a
// marked one, as the synchronous read is.
func TestAnAshbyGeneratedReportGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "ashby", "ASHBY_GENERATE_REPORT", "ASHBY_SYNCHRONOUS_REPORT")
}
