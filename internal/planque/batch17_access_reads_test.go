package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// accessReads are reads whose answer lets its holder in, by what the vendor
// answers: an auth config with its SMTP password and its sign-in providers'
// client secrets, a link that connects a payment account to the team, an
// attachment URL that opens with no sign-in, a project's client keys (each
// lets its holder send events into the project), and repository upload
// tokens, a Discord webhook's token and a Discord invite code. Each is
// marked read-only and named as a read: on an account
// without KIFF's mark none is sent as a read.
var accessReads = []struct{ toolkit, slug string }{
	{"supabase", "SUPABASE_GET_AUTH_CONFIG"},
	{"cal", "CAL_GET_STRIPE_CONNECT_URL"},
	{"wrike", "WRIKE_GET_ATTACHMENTS_URL"},
	{"sentry", "SENTRY_LIST_AN_ORGANIZATION_S_CLIENT_KEYS"},
	{"sentry", "SENTRY_RETRIEVE_PROJECT_KEYS_BY_ORG_AND_PROJECT"},
	{"sentry", "SENTRY_RETRIEVE_PROJECT_KEY_DETAILS"},
	{"sentry", "SENTRY_RETRIEVE_PAGINATED_REPOSITORY_TOKENS"},
	// A webhook's token lets its holder post as the webhook; an invite code
	// adds whoever uses it to the server.
	{"discordbot", "DISCORDBOT_LIST_CHANNEL_WEBHOOKS"},
	{"discordbot", "DISCORDBOT_GET_GUILD_WEBHOOKS"},
	{"discordbot", "DISCORDBOT_GET_WEBHOOK"},
	{"discordbot", "DISCORDBOT_LIST_CHANNEL_INVITES"},
	{"discordbot", "DISCORDBOT_LIST_GUILD_INVITES"},
}

func TestReadsThatAnswerACredentialOrALinkGoOnlyWhereKIFFAsks(t *testing.T) {
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, r := range accessReads {
		tool := connector.Tool{Toolkit: r.toolkit, Slug: r.slug, ReadOnly: true}
		if tool.Reads() {
			t.Errorf("%s: planque calls it a read", r.slug)
		}
		if !(&Server{}).managedUnproved(ten, &tool) {
			t.Errorf("%s: sent on an account without KIFF's mark", r.slug)
		}
		if marked.managedUnproved(ten, &tool) {
			t.Errorf("%s: held on an account KIFF marks", r.slug)
		}
	}
}
