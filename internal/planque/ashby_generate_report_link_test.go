package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Ashby's generated report read answers the same presigned reportData URL as
// its synchronous read, which KIFF's pinned row marks and planque holds
// without KIFF's mark. Under the generate name it's a read: sent on an account
// without the mark, its answer passing the link as it came. It must be held
// there, or answer no presigned link.
func TestAnAshbyGeneratedReportReadIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	tool := connector.Tool{Toolkit: "ashby", Slug: "ASHBY_GENERATE_REPORT", ReadOnly: true}
	if (&Server{}).managedUnproved("ten_floor", &tool) {
		return
	}
	answer := `{"data":{"results":{"status":"complete","reportData":{"url":"https://ashby-reports.s3.amazonaws.com/r.json?X-Amz-Signature=abc&X-Amz-Expires=300"}}},"successful":true}`
	out, ok := withoutLinks("ashby", "ASHBY_GENERATE_REPORT", json.RawMessage(answer))
	if !ok {
		t.Fatal("a JSON answer withheld")
	}
	if s := strings.ToLower(string(out)); strings.Contains(s, "x-amz-signature") || strings.Contains(s, "s3.amazonaws.com") {
		t.Errorf("ASHBY_GENERATE_REPORT: sent as a read without KIFF's mark, and its answer keeps the presigned report link: %s", out)
	}
}
