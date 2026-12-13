package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Wrike's task, folder and account-wide attachment reads take withUrls, which
// answers each attachment's url: "The link for attachment from Wrike is valid
// for 24 hours from when you make the request", the same link the attachment
// URL read answers and Wrike calls a "Public URL". Whoever holds it opens the
// file with no sign-in. The field names no expiry beside it, so the shape rule
// doesn't see it, and the names name no link: on an account without KIFF's
// mark, none of them is sent as a read.
func TestAWrikeAttachmentReadWithURLsGoesOnlyWhereKIFFAsks(t *testing.T) {
	schemas := []json.RawMessage{
		nil,
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"array","items":{"type":"object","properties":{` +
			`"id":{"type":"string"},"name":{"type":"string"},"size":{"type":"integer"},"url":{"type":"string"}}}}}}`),
	}
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, slug := range []string{"WRIKE_GET_TASKS_ATTACHMENTS", "WRIKE_GET_FOLDERS_ATTACHMENTS", "WRIKE_LIST_ATTACHMENTS"} {
		for i, o := range schemas {
			tool := connector.Tool{Toolkit: "wrike", Slug: slug, ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %d): sent on an account without KIFF's mark", slug, i)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %d): held on an account KIFF marks", slug, i)
			}
		}
	}
}
