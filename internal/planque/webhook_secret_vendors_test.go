package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// ClickUp's webhook list answers each webhook's secret, unmasked (ClickUp's
// Get Webhooks reference shows it filled in), and AgentMail's webhook reads
// answer secret, the whsec_ key its deliveries are signed with, which its
// docs say never to expose. Whoever holds one speaks to the person's
// endpoint as the vendor. Each is marked read-only and named as a read, and
// a schema that names only data, or none, doesn't show it: on an account
// without KIFF's mark none is sent as a read.
func TestAnotherVendorsWebhookSecretReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	generic := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object"}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, c := range [][2]string{
		{"clickup", "CLICKUP_GET_WEBHOOKS"},
		{"agent_mail", "AGENT_MAIL_GET_WEBHOOK"},
		{"agent_mail", "AGENT_MAIL_LIST_WEBHOOKS"},
		{"agent_mail", "AGENT_MAIL_GET_INBOX_WEBHOOK"},
		{"agent_mail", "AGENT_MAIL_LIST_INBOX_WEBHOOKS"},
	} {
		for _, o := range []json.RawMessage{nil, generic} {
			tool := connector.Tool{Toolkit: c[0], Slug: c[1], ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): sent on an account without KIFF's mark", c[1], o != nil)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): held on an account KIFF marks", c[1], o != nil)
			}
		}
	}
}
