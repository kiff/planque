package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Zoom's Get a Meeting and Get a Webinar answer start_url, the host's start
// link, signed with the host's zak token on each read: whoever holds it
// starts the meeting as its host, with no sign-in, until the token expires.
// Each is marked read-only, and neither its name nor a schema that names
// start_url beside the join link shows it: on an account without KIFF's
// mark, neither is sent as a read.
func TestAZoomMeetingReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	schemas := []json.RawMessage{
		nil,
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object"}}}`),
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"id":{"type":"integer"},"topic":{"type":"string"},"join_url":{"type":"string"},"start_url":{"type":"string"}}}}}`),
	}
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, slug := range []string{"ZOOM_GET_A_MEETING", "ZOOM_GET_A_WEBINAR"} {
		for i, o := range schemas {
			tool := connector.Tool{Toolkit: "zoom", Slug: slug, ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %d): sent on an account without KIFF's mark", slug, i)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %d): held on an account KIFF marks", slug, i)
			}
		}
	}
}
