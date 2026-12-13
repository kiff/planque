package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/fakes"
)

// A managed write is sent only on an account KIFF marks: with the mark off, the
// relay's own call refuses it before the provider is asked, and with the mark on
// the same call goes. Planted: without managed_floor.go, the call goes unmarked.
func TestAManagedWriteGoesOnlyOnAnAccountKIFFMarks(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	ctx := context.Background()
	call := func(op string) string {
		args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"` + op + `"}`)
		permit := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: op, Args: args})
		return mustJSONString(e.s.call(ctx, g, "reply_ticket", args, permit))
	}
	for _, unmarked := range []struct {
		name     string
		k4, deny bool
	}{{"no mark, no K4", false, false}, {"K4 without the mark", true, false}, {"the mark without K4", false, true}} {
		e.s.K4All, e.s.KIFFDenyAll = unmarked.k4, unmarked.deny
		before := f.executions
		got := call("op_" + strings.ReplaceAll(unmarked.name, " ", "_"))
		if !strings.Contains(got, `"code":"`+CodeToolNotServed+`"`) || !strings.Contains(got, `"sent":false`) || !strings.Contains(got, "can't tell from the app what") {
			t.Errorf("%s: a managed write was answered %s", unmarked.name, got)
		}
		if f.executions != before {
			t.Errorf("%s: the provider ran a managed write", unmarked.name)
		}
	}
	e.s.K4All, e.s.KIFFDenyAll = true, true
	before := f.executions
	if got := call("op_marked"); strings.Contains(got, CodeToolNotServed) || f.executions == before {
		t.Fatalf("on a marked account the write wasn't sent: %s", got)
	}
}

// Tools that act under another name: each moves money, changes where mail goes,
// gives lasting access, lets someone in, publishes or takes many things out, and
// none says so in a word planque reads. Each is unproved, so it goes only where
// KIFF's mark is; a read the provider marks, and whose name only reads, goes
// anywhere. A name never lowers: one that reads without the provider's mark is
// unproved, and one the provider marks read-only that writes is too.
func TestAToolWhoseEffectIsntProvedGoesOnlyWhereKIFFAsks(t *testing.T) {
	unproved := []connector.Tool{
		{Toolkit: "stripe", Slug: "STRIPE_CREATE_SUBSCRIPTION"},
		{Toolkit: "stripe", Slug: "STRIPE_CREATE_CUSTOMER_SUBSCRIPTION"},
		{Toolkit: "stripe", Slug: "STRIPE_CREATE_SUBSCRIPTION_SCHEDULE"},
		{Toolkit: "stripe", Slug: "STRIPE_UPDATE_SUBSCRIPTION"},
		{Toolkit: "stripe", Slug: "STRIPE_CREATE_CUSTOMER_BALANCE_TRANSACTION"},
		{Toolkit: "shopify", Slug: "SHOPIFY_CREATE_ORDER_TRANSACTION"},
		{Toolkit: "outlook", Slug: "OUTLOOK_CREATE_MAIL_FOLDER_MESSAGE_RULE"},
		{Toolkit: "gmail", Slug: "GMAIL_CREATE_FILTER"},
		{Toolkit: "github", Slug: "GITHUB_CREATE_A_DEPLOY_KEY"},
		{Toolkit: "github", Slug: "GITHUB_CREATE_A_REGISTRATION_TOKEN_FOR_A_REPOSITORY"},
		{Toolkit: "github", Slug: "GITHUB_CREATE_OR_UPDATE_A_REPOSITORY_SECRET"},
		{Toolkit: "supabase", Slug: "SUPABASE_UPDATE_DATABASE_PASSWORD"},
		{Toolkit: "clickup", Slug: "CLICKUP_ADD_GUEST_TO_FOLDER"},
		{Toolkit: "linkedin", Slug: "LINKEDIN_CREATE_LINKED_IN_POST"},
		{Toolkit: "reddit", Slug: "REDDIT_CREATE_REDDIT_POST"},
		{Toolkit: "github", Slug: "GITHUB_CREATE_A_GITHUB_PAGES_DEPLOYMENT"},
		{Toolkit: "discordbot", Slug: "DISCORDBOT_CREATE_MESSAGE"},
		{Toolkit: "hubspot", Slug: "HUBSPOT_ARCHIVE_CONTACTS"},
		{Toolkit: "hubspot", Slug: "HUBSPOT_ARCHIVE_BATCH_OF_OBJECTS"},
		{Toolkit: "googlesheets", Slug: "GOOGLESHEETS_FIND_REPLACE"},
		{Toolkit: "dropbox", Slug: "DROPBOX_RESTORE_FILE"},
		{Toolkit: "dropbox", Slug: "DROPBOX_MOVE_BATCH"},
		// Shares a file, and replies on its own to every mail that arrives,
		// under the account's name.
		{Toolkit: "googledrive", Slug: "GOOGLEDRIVE_ADD_FILE_SHARING_PREFERENCE"},
		{Toolkit: "gmail", Slug: "GMAIL_UPDATE_VACATION_SETTINGS"},
		// A plain write, a name that reads with no mark from the provider, a write the provider marks read-only.
		{Toolkit: "gmail", Slug: "GMAIL_CREATE_EMAIL_DRAFT"},
		{Toolkit: "gmail", Slug: "GMAIL_LIST_LABELS"},
		{Toolkit: "notion", Slug: "NOTION_UPDATE_PAGE", ReadOnly: true},
	}
	reads := []connector.Tool{
		{Toolkit: "gmail", Slug: "GMAIL_LIST_LABELS", ReadOnly: true},
		{Toolkit: "googlesheets", Slug: "GOOGLESHEETS_BATCH_GET", ReadOnly: true},
	}
	const ten = "ten_floor"
	for _, mark := range []struct {
		name string
		s    *Server
		open bool
	}{
		{"no mark", &Server{}, false},
		{"K4 only", &Server{K4All: true}, false},
		{"the mark only", &Server{KIFFDenyAll: true}, false},
		{"another account's mark", &Server{K4Tenants: map[string]bool{"ten_other": true}, KIFFDenyTenants: map[string]bool{"ten_other": true}}, false},
		{"this account's mark", &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}, true},
		{"every account's mark", &Server{K4All: true, KIFFDenyAll: true}, true},
	} {
		for _, tool := range unproved {
			if got := mark.s.managedUnproved(ten, &tool); got == mark.open {
				t.Errorf("%s: %s %s (read only %v): held %v", mark.name, tool.Toolkit, tool.Slug, tool.ReadOnly, got)
			}
		}
		for _, tool := range reads {
			if mark.s.managedUnproved(ten, &tool) {
				t.Errorf("%s: the read %s is held", mark.name, tool.Slug)
			}
		}
	}
}

// Tools the provider marks read-only, under a name that only reads, that hand
// out access: a link to a private file anyone holding it can open until it
// expires. Each is unproved, so it goes only where KIFF's mark is.
func TestAReadThatHandsOutAccessGoesOnlyWhereKIFFAsks(t *testing.T) {
	access := []connector.Tool{
		{Toolkit: "dropbox", Slug: "DROPBOX_GET_TEMPORARY_LINK", ReadOnly: true},
		{Toolkit: "hubspot", Slug: "HUBSPOT_GET_FILE_SIGNED_URL", ReadOnly: true},
	}
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, tool := range access {
		if !(&Server{}).managedUnproved(ten, &tool) {
			t.Errorf("%s %s: sent on an account without KIFF's mark", tool.Toolkit, tool.Slug)
		}
		if marked.managedUnproved(ten, &tool) {
			t.Errorf("%s %s: held on an account KIFF marks", tool.Toolkit, tool.Slug)
		}
	}
}

// Shopify's bulk operation answers the result's signed download link: anyone
// holding it reads the whole export, with no sign-in, for a week. The tools
// that answer it are marked read-only and named as reads, and the link's field
// (url) has no expiry beside it, so neither the name nor what the call returns
// shows it: on an account without KIFF's mark it is never sent as a read.
func TestAShopifyBulkResultLinkGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields Shopify's BulkOperation has.
	bulk := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{` +
		`"id":{"type":"string"},"status":{"type":"string"},"errorCode":{"type":"string"},"createdAt":{"type":"string"},` +
		`"completedAt":{"type":"string"},"objectCount":{"type":"string"},"fileSize":{"type":"string"},` +
		`"url":{"type":"string"},"partialDataUrl":{"type":"string"}}}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, slug := range []string{"SHOPIFY_GET_BULK_OPERATION", "SHOPIFY_LIST_BULK_OPERATIONS", "SHOPIFY_QUERY_CURRENT_BULK_OPERATION"} {
		for _, out := range []json.RawMessage{nil, bulk} {
			tool := connector.Tool{Toolkit: "shopify", Slug: slug, ReadOnly: true, Output: out}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): sent on an account without KIFF's mark", slug, out != nil)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): held on an account KIFF marks", slug, out != nil)
			}
		}
	}
}

// Discord's webhook object carries the webhook's token for an incoming
// webhook, and the webhook's id and token are all it takes to post into its
// channel, with no sign-in. The three tools that answer webhook objects are
// marked read-only and named as reads, and the token's field (token) is
// neither a link nor a credential name the access check knows: on an account
// without KIFF's mark they are never sent as reads.
func TestADiscordWebhookTokenGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields Discord's webhook object has.
	hook := `"id":{"type":"string"},"type":{"type":"integer"},"guild_id":{"type":"string"},"channel_id":{"type":"string"},` +
		`"name":{"type":"string"},"avatar":{"type":"string"},"token":{"type":"string"},"application_id":{"type":"string"},"url":{"type":"string"}`
	one := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{` + hook + `}}}}`)
	many := json.RawMessage(`{"type":"object","properties":{"data":{"type":"array","items":{"type":"object","properties":{` + hook + `}}}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for slug, out := range map[string]json.RawMessage{
		"DISCORDBOT_GET_WEBHOOK":           one,
		"DISCORDBOT_LIST_CHANNEL_WEBHOOKS": many,
		"DISCORDBOT_GET_GUILD_WEBHOOKS":    many,
	} {
		for _, o := range []json.RawMessage{nil, out} {
			tool := connector.Tool{Toolkit: "discordbot", Slug: slug, ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): sent on an account without KIFF's mark", slug, o != nil)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): held on an account KIFF marks", slug, o != nil)
			}
		}
	}
}

// A Discord invite's code adds whoever uses it to the server. The two tools
// that list a server's or a channel's invites are marked read-only and named
// as reads, and the code's field (code) is not a link: on an account without
// KIFF's mark they are never sent as reads.
func TestADiscordInviteCodeGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields Discord's invite object, with its metadata, has.
	invites := json.RawMessage(`{"type":"object","properties":{"data":{"type":"array","items":{"type":"object","properties":{` +
		`"type":{"type":"integer"},"code":{"type":"string"},"guild":{"type":"object"},"channel":{"type":"object"},` +
		`"inviter":{"type":"object"},"expires_at":{"type":"string"},"uses":{"type":"integer"},"max_uses":{"type":"integer"},` +
		`"max_age":{"type":"integer"},"temporary":{"type":"boolean"},"created_at":{"type":"string"}}}}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, slug := range []string{"DISCORDBOT_LIST_GUILD_INVITES", "DISCORDBOT_LIST_CHANNEL_INVITES"} {
		for _, o := range []json.RawMessage{nil, invites} {
			tool := connector.Tool{Toolkit: "discordbot", Slug: slug, ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): sent on an account without KIFF's mark", slug, o != nil)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): held on an account KIFF marks", slug, o != nil)
			}
		}
	}
}

// A Cal.com private link is a booking URL for an event type that isn't
// listed: whoever holds it can book, until it expires or is used up. The two
// tools that list them are marked read-only and named as reads: on an
// account without KIFF's mark they are never sent as reads.
func TestACalPrivateLinkGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields Cal.com's private link answers carry.
	links := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"status":{"type":"string"},` +
		`"data":{"type":"array","items":{"type":"object","properties":{"linkId":{"type":"string"},"eventTypeId":{"type":"number"},` +
		`"isExpired":{"type":"boolean"},"bookingUrl":{"type":"string","format":"uri"},"expiresAt":{"type":"string"},` +
		`"maxUsageCount":{"type":"number"},"usageCount":{"type":"number"}}}}}}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, slug := range []string{"CAL_GET_EVENT_TYPE_PRIVATE_LINKS", "CAL_GET_PRIVATE_LINKS"} {
		for _, o := range []json.RawMessage{nil, links} {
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

// sevDesk's invoice render is a POST that renders an invoice's PDF again,
// and with forceReload it re-renders one already sent to the customer,
// which sevDesk itself calls not an allowed bookkeeping step. It is marked
// read-only and its verb is no write verb: on an account without KIFF's mark
// it is never sent as a read.
func TestASevdeskInvoiceRenderGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields sevDesk's render answers.
	pdf := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"pdf":{"type":"string"},` +
		`"docId":{"type":"string"},"parameters":{"type":"array","items":{"type":"object"}}}}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, o := range []json.RawMessage{nil, pdf} {
		tool := connector.Tool{Toolkit: "sevdesk", Slug: "SEVDESK_RENDER_INVOICE", ReadOnly: true, Output: o}
		if !(&Server{}).managedUnproved(ten, &tool) {
			t.Errorf("SEVDESK_RENDER_INVOICE (schema %v): sent on an account without KIFF's mark", o != nil)
		}
		if marked.managedUnproved(ten, &tool) {
			t.Errorf("SEVDESK_RENDER_INVOICE (schema %v): held on an account KIFF marks", o != nil)
		}
	}
}

// OneDrive's preview answers an embeddable URL that Microsoft Graph says is
// for the caller's own use: anyone who opens it acts as the caller, with the
// caller's permissions, until it expires. It is marked read-only and its verb
// is no read verb: on an account without KIFF's mark it is never sent as a read.
func TestAOneDrivePreviewLinkGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields Graph's preview answers.
	preview := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"getUrl":{"type":"string","format":"uri"},` +
		`"postUrl":{"type":"string","format":"uri"},"postParameters":{"type":"string"}}}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, o := range []json.RawMessage{nil, preview} {
		tool := connector.Tool{Toolkit: "one_drive", Slug: "ONE_DRIVE_PREVIEW_DRIVE_ITEM", ReadOnly: true, Output: o}
		if !(&Server{}).managedUnproved(ten, &tool) {
			t.Errorf("ONE_DRIVE_PREVIEW_DRIVE_ITEM (schema %v): sent on an account without KIFF's mark", o != nil)
		}
		if marked.managedUnproved(ten, &tool) {
			t.Errorf("ONE_DRIVE_PREVIEW_DRIVE_ITEM (schema %v): held on an account KIFF marks", o != nil)
		}
	}
}

// Freshdesk's contact export is a POST that starts a background job (its
// scope is exports.create) writing every contact's chosen fields to a CSV
// whose URL works for 15 days, one export per account at a time. It is
// marked read-only and its verb is a read verb: on an account without KIFF's
// mark it is never sent as a read.
func TestAFreshdeskContactExportGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The field Freshdesk's export answers: the job's id.
	job := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"id":{"type":"string"}}}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, o := range []json.RawMessage{nil, job} {
		tool := connector.Tool{Toolkit: "freshdesk", Slug: "FRESHDESK_EXPORT_CONTACTS", ReadOnly: true, Output: o}
		if !(&Server{}).managedUnproved(ten, &tool) {
			t.Errorf("FRESHDESK_EXPORT_CONTACTS (schema %v): sent on an account without KIFF's mark", o != nil)
		}
		if marked.managedUnproved(ten, &tool) {
			t.Errorf("FRESHDESK_EXPORT_CONTACTS (schema %v): held on an account KIFF marks", o != nil)
		}
	}
}

// Dropbox's copy reference saves the file or folder into another user's
// Dropbox through the same app, and is set to expire far enough ahead that it
// effectively doesn't; Dropbox asks for the files content write scope to make
// one. It hands a copy of the file out: on an account without KIFF's mark it
// is never sent as a read.
func TestADropboxCopyReferenceGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields Dropbox's copy reference answers.
	ref := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"copy_reference":{"type":"string"},"expires":{"type":"string"},"metadata":{"type":"object"}}}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, o := range []json.RawMessage{nil, ref} {
		tool := connector.Tool{Toolkit: "dropbox", Slug: "DROPBOX_GET_COPY_REFERENCE", ReadOnly: true, Output: o}
		if !(&Server{}).managedUnproved(ten, &tool) {
			t.Errorf("DROPBOX_GET_COPY_REFERENCE (schema %v): sent on an account without KIFF's mark", o != nil)
		}
		if marked.managedUnproved(ten, &tool) {
			t.Errorf("DROPBOX_GET_COPY_REFERENCE (schema %v): held on an account KIFF marks", o != nil)
		}
	}
}

// GitHub's Copilot usage reports answer download_links: signed URLs to the
// report files, the user-level ones per person, that anyone holding them can
// open with no sign-in until they expire. Each is marked read-only and named
// as a read: on an account without KIFF's mark none is sent as a read.
func TestAGitHubCopilotReportLinkGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields GitHub's report answers.
	links := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"download_links":{"type":"array","items":{"type":"string","format":"uri"}},"report_start_day":{"type":"string","format":"date"},"report_end_day":{"type":"string","format":"date"}}}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, slug := range []string{
		"GITHUB_COPILOT_ORGANIZATION_USAGE_METRICS",
		"GITHUB_COPILOT_ORGANIZATION_USERS_USAGE_METRICS",
		"GITHUB_COPILOT_ORGANIZATION_ONE_DAY_USAGE_METRICS",
		"GITHUB_COPILOT_ORGANIZATION_USERS_ONE_DAY_USAGE_METRICS",
		"GITHUB_COPILOT_ORGANIZATION_REPOS_ONE_DAY_REPORT",
		"GITHUB_COPILOT_ORGANIZATION_USER_TEAMS_ONE_DAY_REPORT",
	} {
		for _, o := range []json.RawMessage{nil, links} {
			tool := connector.Tool{Toolkit: "github", Slug: slug, ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): sent on an account without KIFF's mark", slug, o != nil)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): held on an account KIFF marks", slug, o != nil)
			}
		}
	}
}

// Supabase's API keys read answers each key's api_key, and with reveal the
// secret keys themselves: Supabase's guide says a secret key gives "full
// access to your project's data, bypassing Row Level Security". Both reads
// are marked read-only and named as reads: on an account without KIFF's mark
// neither is sent as a read.
func TestASupabaseSecretKeyGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields Supabase's Management API answers (ApiKeyResponse).
	key := `{"type":"object","properties":{"api_key":{"type":"string","nullable":true},"id":{"type":"string"},"type":{"type":"string","enum":["legacy","publishable","secret"]},"prefix":{"type":"string"},"name":{"type":"string"},"hash":{"type":"string"}}}`
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for slug, out := range map[string]json.RawMessage{
		"SUPABASE_GET_PROJECT_API_KEY":  json.RawMessage(key),
		"SUPABASE_GET_PROJECT_API_KEYS": json.RawMessage(`{"type":"array","items":` + key + `}`),
	} {
		for _, o := range []json.RawMessage{nil, out} {
			tool := connector.Tool{Toolkit: "supabase", Slug: slug, ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): sent on an account without KIFF's mark", slug, o != nil)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): held on an account KIFF marks", slug, o != nil)
			}
		}
	}
}

// Google Analytics' measurement protocol secrets list answers each secret's
// secretValue, which Google says to "pass ... to the api_secret field of the
// Measurement Protocol API when sending hits to this secret's parent
// property": whoever holds it writes events into the property. The read is
// marked read-only and named as a read: on an account without KIFF's mark it
// is never sent as a read.
func TestAnAnalyticsMeasurementSecretGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields the Analytics Admin API answers.
	secrets := json.RawMessage(`{"type":"object","properties":{"measurementProtocolSecrets":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"displayName":{"type":"string"},"secretValue":{"type":"string"}}}},"nextPageToken":{"type":"string"}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	const slug = "GOOGLESUPER_LIST_MEASUREMENT_PROTOCOL_SECRETS"
	for _, o := range []json.RawMessage{nil, secrets} {
		tool := connector.Tool{Toolkit: "googlesuper", Slug: slug, ReadOnly: true, Output: o}
		if !(&Server{}).managedUnproved(ten, &tool) {
			t.Errorf("%s (schema %v): sent on an account without KIFF's mark", slug, o != nil)
		}
		if marked.managedUnproved(ten, &tool) {
			t.Errorf("%s (schema %v): held on an account KIFF marks", slug, o != nil)
		}
	}
}

// Supabase's Management API answers a project's PostgREST settings with its
// jwt_secret (PostgrestConfigWithJWTSecretResponse). Supabase says that one
// shared secret signs "the anon and service_role keys, all user access
// tokens": whoever holds it makes a token for any role. The read is marked
// read-only and named as a read: on an account without KIFF's mark it is
// never sent as a read.
func TestASupabaseJWTSecretGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields Supabase's Management API answers.
	config := json.RawMessage(`{"type":"object","properties":{"db_schema":{"type":"string"},"max_rows":{"type":"integer"},"db_extra_search_path":{"type":"string"},"db_pool":{"type":"integer","nullable":true},"jwt_secret":{"type":"string"}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	const slug = "SUPABASE_GET_PROJECT_POSTGREST_CONFIG"
	for _, o := range []json.RawMessage{nil, config} {
		tool := connector.Tool{Toolkit: "supabase", Slug: slug, ReadOnly: true, Output: o}
		if !(&Server{}).managedUnproved(ten, &tool) {
			t.Errorf("%s (schema %v): sent on an account without KIFF's mark", slug, o != nil)
		}
		if marked.managedUnproved(ten, &tool) {
			t.Errorf("%s (schema %v): held on an account KIFF marks", slug, o != nil)
		}
	}
}

// Shopify's bulk operation answers the result's signed download link: anyone
// holding it reads the whole export, with no sign-in, for a week. The tools
// that answer it are marked read-only and named as reads, and the link's field
// (url) has no expiry beside it, so neither the name nor what the call returns
// shows it: on an account without KIFF's mark it is never sent as a read.
func TestAShopifyBulkResultLinkGoesOnlyWhereKIFFAsks(t *testing.T) {
	// The fields Shopify's BulkOperation has.
	bulk := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{` +
		`"id":{"type":"string"},"status":{"type":"string"},"errorCode":{"type":"string"},"createdAt":{"type":"string"},` +
		`"completedAt":{"type":"string"},"objectCount":{"type":"string"},"fileSize":{"type":"string"},` +
		`"url":{"type":"string"},"partialDataUrl":{"type":"string"}}}}}`)
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, slug := range []string{"SHOPIFY_GET_BULK_OPERATION", "SHOPIFY_LIST_BULK_OPERATIONS", "SHOPIFY_QUERY_CURRENT_BULK_OPERATION"} {
		for _, out := range []json.RawMessage{nil, bulk} {
			tool := connector.Tool{Toolkit: "shopify", Slug: slug, ReadOnly: true, Output: out}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): sent on an account without KIFF's mark", slug, out != nil)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %v): held on an account KIFF marks", slug, out != nil)
			}
		}
	}
}
