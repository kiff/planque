package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Mailchimp's account export answers download_url, a signed link to the
// account's whole export (audiences, campaigns, reports) that "provides
// direct and unauthorized user access to your account's data without any
// kind of user verification" for up to 90 days (Mailchimp's account exports
// guide). HubSpot's CRM export status answers result, a link that "can be
// accessed without any additional authorization" until it expires, five
// minutes after the request (HubSpot's exports guide). Each is marked
// read-only and named as a read, and neither schema names an expiry beside
// the link: on an account without KIFF's mark none is sent as a read.
func TestAnExportDownloadLinkGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields each vendor's reference answers.
	export := `{"type":"object","properties":{"export_id":{"type":"integer"},"started":{"type":"string"},"finished_at":{"type":"string"},"size_in_bytes":{"type":"integer"},"download_url":{"type":"string"},"include_stages":{"type":"array","items":{"type":"string"}},"since_timestamp":{"type":"string"}}}`
	status := `{"type":"object","properties":{"status":{"type":"string"},"result":{"type":"string"},"requestedAt":{"type":"string"},"startedAt":{"type":"string"},"completedAt":{"type":"string"},"numErrors":{"type":"integer"}}}`
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, c := range []struct {
		toolkit, slug string
		out           json.RawMessage
	}{
		{"mailchimp", "MAILCHIMP_GET_ACCOUNT_EXPORT_INFO", json.RawMessage(`{"type":"object","properties":{"data":` + export + `}}`)},
		{"mailchimp", "MAILCHIMP_LIST_ACCOUNT_EXPORTS", json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"exports":{"type":"array","items":` + export + `},"total_items":{"type":"integer"}}}}}`)},
		{"hubspot", "HUBSPOT_GET_CRM_EXPORT_STATUS", json.RawMessage(`{"type":"object","properties":{"data":` + status + `}}`)},
	} {
		for _, o := range []json.RawMessage{nil, c.out} {
			tool := connector.Tool{Toolkit: c.toolkit, Slug: c.slug, ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): sent on an account without KIFF's mark", c.slug, o != nil)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): held on an account KIFF marks", c.slug, o != nil)
			}
		}
	}
}
