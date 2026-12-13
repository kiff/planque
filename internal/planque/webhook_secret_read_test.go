package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Cal.com's webhook reads answer each webhook with its secret, the key its
// deliveries are signed with (x-cal-signature-256, an HMAC of the body).
// Cal.com's API exposes it as stored, unmasked, where a custom header's value
// is always "***". Whoever holds it signs a delivery the subscriber takes as
// Cal.com's. A schema that names secret is held already; one that names only
// data, or none, isn't, and every one of these reads is marked read-only and
// named as a read: on an account without KIFF's mark none is sent as a read.
func TestAWebhookReadThatAnswersItsSigningSecretGoesOnlyWhereKIFFAsks(t *testing.T) {
	// Only the envelope, as a provider's schema often gives it.
	generic := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object"},"status":{"type":"string"}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, slug := range []string{
		"CAL_GET_WEBHOOK_BY_ID",
		"CAL_RETRIEVE_WEBHOOKS_LIST",
		"CAL_FETCH_WEBHOOK_BY_EVENT_TYPE_ID",
		"CAL_RETRIEVE_WEBHOOKS_FOR_EVENT_TYPE",
		"CAL_GET_TEAM_EVENT_TYPE_WEBHOOK",
		"CAL_GET_TEAM_EVENT_TYPE_WEBHOOKS",
		"CAL_RETRIEVE_ORGANIZATION_WEBHOOKS_BY_ORG_ID",
		"CAL_RETRIEVE_ORGANIZATION_WEBHOOK_BY_ID",
		"CAL_RETRIEVE_WEBHOOK_DETAILS_FOR_OAUTH_CLIENT",
	} {
		for _, o := range []json.RawMessage{nil, generic} {
			tool := connector.Tool{Toolkit: "cal", Slug: slug, ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): sent on an account without KIFF's mark", slug, o != nil)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): held on an account KIFF marks", slug, o != nil)
			}
		}
	}
}
