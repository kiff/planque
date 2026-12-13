package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Asana's attachment reads answer download_url, a signed storage link valid
// for about two minutes; monday.com's asset read answers public_url, which
// anyone can open for an hour; and Airtable's attachment read answers
// download URLs that open without Airtable access for a couple of hours.
// Each is marked read-only and named as a read, and neither its name nor a
// schema that names the link shows it: on an account without KIFF's mark,
// none is sent as a read.
func TestAnAttachmentLinkReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	schemas := []json.RawMessage{
		nil,
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object"}}}`),
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"name":{"type":"string"},"download_url":{"type":"string"},"public_url":{"type":"string"},"url":{"type":"string"}}}}}`),
	}
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, c := range [][2]string{
		{"asana", "ASANA_GET_ATTACHMENT"},
		{"asana", "ASANA_GET_TASK_ATTACHMENTS"},
		{"monday", "MONDAY_GET_ASSETS"},
		{"airtable", "AIRTABLE_GET_ATTACHMENT_INFO"},
	} {
		for i, o := range schemas {
			tool := connector.Tool{Toolkit: c[0], Slug: c[1], ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %d): sent on an account without KIFF's mark", c[1], i)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %d): held on an account KIFF marks", c[1], i)
			}
		}
	}
}
