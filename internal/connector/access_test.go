package connector

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/deploy/guides"
)

// responsesSHA256 pins testdata/access-responses.json. KIFF's gateway keeps
// the same file under the same hash, so the two read one contract.
const responsesSHA256 = "589c35d598782d1d50952726231083c9eea4a1422b6f7d938687f6727f2ebd58"

type accessCase struct {
	Case     string          `json:"case"`
	Tool     string          `json:"tool"`
	Response json.RawMessage `json:"response"`
	Access   bool            `json:"access"`
}

func accessContract(t *testing.T) []accessCase {
	t.Helper()
	b, err := os.ReadFile("testdata/access-responses.json")
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != responsesSHA256 {
		t.Fatalf("access-responses.json isn't the pinned contract: change it in both repositories, and both hashes")
	}
	var f struct {
		Cases []accessCase `json:"cases"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) == 0 {
		t.Fatal("no cases")
	}
	return f.Cases
}

// A response's shape alone decides, with the name rule out of it: each case
// of the shared contract, under a name that says nothing (ACME_GET_X), so
// only the response can raise it. Planted: without each signal, its cases
// read.
func TestAResponseThatHandsOutAccessIsNoRead(t *testing.T) {
	for _, c := range accessContract(t) {
		resp := c.Response
		if string(resp) == "null" {
			resp = nil
		}
		if got := AccessByResponse(resp); got != c.Access {
			t.Errorf("%s: hands out access %v, want %v", c.Case, got, c.Access)
		}
		if got := HandsOutAccess("acme", "ACME_GET_X", resp); got != c.Access {
			t.Errorf("%s, under a plain name: hands out access %v, want %v", c.Case, got, c.Access)
		}
	}
}

// The two real tools, each with the name rule switched off: HubSpot's signed
// URL is raised by its response alone, and Dropbox's temporary link, whose
// response says nothing of the four hours, by its reviewed guide row alone.
// QuickBooks' attachable reads, whose download link has nothing beside it,
// are held by their reviewed rows too.
func TestTheRealToolsAreHeldWithTheNameRuleOff(t *testing.T) {
	byTool := map[string]json.RawMessage{}
	for _, c := range accessContract(t) {
		byTool[c.Tool] = c.Response
	}
	if !AccessByResponse(byTool["HUBSPOT_GET_FILE_SIGNED_URL"]) {
		t.Error("HubSpot's signed URL: not raised by its response")
	}
	for _, tl := range []Tool{
		{Toolkit: "dropbox", Slug: "DROPBOX_GET_TEMPORARY_LINK"},
		{Toolkit: "quickbooks", Slug: "QUICKBOOKS_GET_ATTACHABLE"},
		{Toolkit: "quickbooks", Slug: "QUICKBOOKS_QUERY_ATTACHABLE"},
		{Toolkit: "hubspot", Slug: "HUBSPOT_GET_FILE_SIGNED_URL"},
	} {
		if !reviewedWrite(tl.Toolkit, tl.Slug) {
			t.Errorf("%s: no reviewed write row", tl.Slug)
		}
		tl.ReadOnly, tl.Output = true, byTool[tl.Slug]
		if tl.Reads() {
			t.Errorf("%s: a read", tl.Slug)
		}
	}
	// A reviewed read stays one.
	if reviewedWrite("dropbox", "DROPBOX_GET_METADATA") || !(Tool{Toolkit: "dropbox", Slug: "DROPBOX_GET_METADATA", ReadOnly: true}).Reads() {
		t.Error("DROPBOX_GET_METADATA: not a read")
	}
}

// GitHub's Copilot usage reports hand out signed download links, which
// neither their schema nor their name shows: they're held by their reviewed
// entries, with or without a schema. A Copilot read that answers no link
// stays one.
func TestTheCopilotReportsAreHeldByTheirReviewedEntries(t *testing.T) {
	links := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"download_links":{"type":"array","items":{"type":"string","format":"uri"}},"report_start_day":{"type":"string","format":"date"},"report_end_day":{"type":"string","format":"date"}}}}}`)
	if AccessByResponse(links) {
		t.Fatal("the report's schema alone raises it: the entries would be needless")
	}
	// The six Copilot reports; the contents read beside them has its own test.
	copilot := slices.DeleteFunc(slices.Clone(heldByReview("github")), func(s string) bool { return !strings.Contains(s, "_COPILOT_") })
	if len(copilot) != 6 {
		t.Fatalf("github: %d Copilot entries, want 6", len(copilot))
	}
	for _, slug := range copilot {
		if accessByName("github", slug) {
			t.Errorf("%s: raised by its name, the entry would be needless", slug)
		}
		for _, o := range []json.RawMessage{nil, links} {
			if (Tool{Toolkit: "github", Slug: slug, ReadOnly: true, Output: o}).Reads() {
				t.Errorf("%s (schema %v): a read", slug, o != nil)
			}
		}
		// In another app's case, or with a letter changed, the entry doesn't hold.
		if reviewedWrite("gitlab", slug) || reviewedWrite("github", slug+"_X") {
			t.Errorf("%s: the entry holds beyond its own tool", slug)
		}
	}
	if !reviewedWrite("GitHub", "github_copilot_organization_usage_metrics") {
		t.Error("an entry is matched by case")
	}
	for _, slug := range []string{"GITHUB_GET_COPILOT_ORGANIZATION_DETAILS", "GITHUB_LIST_COPILOT_SEATS_FOR_ORGANIZATION"} {
		if !(Tool{Toolkit: "github", Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s: no longer a read", slug)
		}
	}
}

// A read that answers a credential under a name and a catalog schema that say
// none of it is held by its reviewed entry: Analytics' measurement protocol
// secrets (secretValue lets its holder send hits into the property) and
// Supabase's API keys (with reveal, the secret keys). Their neighbours that
// answer no secret stay reads.
func TestTheCredentialReadsAreHeldByTheirReviewedEntries(t *testing.T) {
	secrets := json.RawMessage(`{"type":"object","properties":{"measurementProtocolSecrets":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"displayName":{"type":"string"},"secretValue":{"type":"string"}}}},"nextPageToken":{"type":"string"}}}`)
	generic := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object"},"successful":{"type":"boolean"},"error":{"type":"string"}}}`)
	held := map[string][]json.RawMessage{
		"googlesuper":      {nil, secrets, generic},
		"supabase":         {nil, generic},
		"google_analytics": {nil, secrets, generic},
	}
	for toolkit, outs := range held {
		if len(heldByReview(toolkit)) == 0 {
			t.Fatalf("%s: no reviewed entries", toolkit)
		}
		for _, slug := range heldByReview(toolkit) {
			// planque's own entries only: KIFF's pinned rows are copied byte for
			// byte, and may hold a tool planque's name rule holds too.
			if slices.Contains(reviewedHeld[toolkit], slug) && accessByName(toolkit, slug) {
				t.Errorf("%s: raised by its name, the entry would be needless", slug)
			}
			for _, o := range outs {
				if (Tool{Toolkit: toolkit, Slug: slug, ReadOnly: true, Output: o}).Reads() {
					t.Errorf("%s (schema %s): a read", slug, o)
				}
			}
			if reviewedWrite("googlesheets", slug) || reviewedWrite(toolkit, slug+"_X") {
				t.Errorf("%s: the entry holds beyond its own tool", slug)
			}
		}
	}
	jwt := json.RawMessage(`{"type":"object","properties":{"db_schema":{"type":"string"},"max_rows":{"type":"integer"},"db_extra_search_path":{"type":"string"},"jwt_secret":{"type":"string"}}}`)
	if (Tool{Toolkit: "supabase", Slug: "SUPABASE_GET_PROJECT_POSTGREST_CONFIG", ReadOnly: true, Output: jwt}).Reads() {
		t.Error("SUPABASE_GET_PROJECT_POSTGREST_CONFIG with Supabase's own schema: a read")
	}
	if AccessByResponse(secrets) {
		t.Error("the secrets list's schema alone raises it: its entry would be needless")
	}
	// Supabase's signing keys read is held by KIFF's reviewed row (hands_out
	// credential), until a live read shows an HS256 key's public_jwk is null:
	// TestSupabasesSigningKeysAreHeldUntilProved.
	for _, r := range []struct{ toolkit, slug string }{
		{"supabase", "SUPABASE_GET_PROJECT_LEGACY_API_KEYS"},
		{"googlesuper", "GOOGLESUPER_LIST_PROPERTIES"},
		{"github", "GITHUB_GET_A_REPOSITORY_SECRET"},
	} {
		if !(Tool{Toolkit: r.toolkit, Slug: r.slug, ReadOnly: true}).Reads() {
			t.Errorf("%s: no longer a read", r.slug)
		}
	}
}

// The name is a backstop that only raises: it ends in a link that lets its
// holder in or a credential, once what the read goes by or is for comes off.
func TestANameThatHandsOutAccessOnlyRaises(t *testing.T) {
	for _, c := range []struct {
		toolkit, slug string
		access        bool
	}{
		{"dropbox", "DROPBOX_GET_TEMPORARY_LINK", true},
		{"dropbox", "DROPBOX_GET_COPY_REFERENCE", true},
		{"hubspot", "HUBSPOT_GET_FILE_SIGNED_URL", true},
		{"agent_mail", "AGENT_MAIL_GET_DOMAIN_SETUP_LINK", true},
		{"shopify", "SHOPIFY_GET_STOREFRONT_ACCESS_TOKENS", true},
		{"dropbox", "DROPBOX_LIST_SHARED_LINKS", true},
		{"acme", "ACME_GET_ACCESS_TOKEN_FROM_REFRESH_TOKEN", true},
		{"acme", "ACME_GET_SIGNED_URL_FOR_UPLOAD", true},
		{"dropbox", "DROPBOX_GET_SHARED_LINK_FILE", false},
		{"dropbox", "DROPBOX_GET_SHARED_LINK_METADATA", false},
		{"one_drive", "ONE_DRIVE_GET_DRIVE_ITEM_BY_SHARING_URL", false},
		{"acme", "ACME_LIST_ITEMS_FOR_USER", false},
		{"gmail", "GMAIL_LIST_LABELS", false},
	} {
		if got := accessByName(c.toolkit, c.slug); got != c.access {
			t.Errorf("%s: hands out access %v, want %v", c.slug, got, c.access)
		}
		if got := HandsOutAccess(c.toolkit, c.slug, nil); got != c.access {
			t.Errorf("%s with no schema: hands out access %v, want %v", c.slug, got, c.access)
		}
	}
	// A description is never read: words say nothing here.
	if (Tool{Toolkit: "acme", Slug: "ACME_GET_FILE", ReadOnly: true, Description: "Get a temporary link to stream content of a file. This link will expire in four hours."}).Reads() == false {
		t.Error("a description's words made a read a write")
	}
}

// A schema whose definitions each reference the others is walked within a
// bound, never forever.
func TestAnAccessWalkIsBounded(t *testing.T) {
	cyc := json.RawMessage(`{"$ref":"#/$defs/A","$defs":{"A":{"type":"object","properties":{"b":{"$ref":"#/$defs/B"}}},"B":{"type":"object","properties":{"a":{"$ref":"#/$defs/A"}}}}}`)
	if AccessByResponse(cyc) {
		t.Error("a cycle with no access in it hands out access")
	}
}

// A schema too big to walk whole is held as access, and the walk reads the
// same each time: 600 plain objects, then a link beside its expiry, is access
// on every run; so is 600 plain objects with nothing after them, since what
// wasn't read can't be said to let no one in. Under the limit, plain objects
// are no access.
func TestASchemaPastTheWalksLimitIsHeld(t *testing.T) {
	schema := func(n int, tail string) json.RawMessage {
		var props []string
		for i := range n {
			props = append(props, fmt.Sprintf(`"p%03d":{"type":"object","properties":{"name":{"type":"string"}}}`, i))
		}
		if tail != "" {
			props = append(props, tail)
		}
		return json.RawMessage(`{"type":"object","properties":{` + strings.Join(props, ",") + `}}`)
	}
	link := `"zz":{"type":"object","properties":{"download_url":{"type":"string"},"expires_at":{"type":"string"}}}`
	for run := range 20 {
		if !AccessByResponse(schema(600, link)) {
			t.Fatalf("run %d: a link beside its expiry past the walk's limit reads as no access", run)
		}
		if !AccessByResponse(schema(600, "")) {
			t.Fatalf("run %d: a schema past the walk's limit reads as no access", run)
		}
	}
	if AccessByResponse(schema(100, "")) {
		t.Fatal("100 plain objects read as access")
	}
	if !AccessByResponse(schema(100, link)) {
		t.Fatal("a link beside its expiry under the limit reads as no access")
	}
}

// A property read as more schemas than maxFacets is held: the alternatives
// past the bound, a secret among them, weren't read.
func TestAPropertyPastTheFacetBoundIsHeld(t *testing.T) {
	alts := []any{}
	for i := 0; i < maxFacets+8; i++ {
		alts = append(alts, map[string]any{"type": "integer"})
	}
	b, _ := json.Marshal(map[string]any{"type": "object", "properties": map[string]any{
		"value": map[string]any{"anyOf": append(alts, map[string]any{"type": "string", "format": "password"})},
	}})
	if !AccessByResponse(b) {
		t.Error("a property past the facet bound, with a secret beyond it, reads as no access")
	}
	b, _ = json.Marshal(map[string]any{"type": "object", "properties": map[string]any{
		"value": map[string]any{"anyOf": alts[:4]},
	}})
	if AccessByResponse(b) {
		t.Error("a property with four plain alternatives reads as access")
	}
}

// A non-empty output that isn't JSON is held; no output, or null, is none.
func TestAnOutputThatIsntJSONIsHeld(t *testing.T) {
	for out, want := range map[string]bool{"not json": true, "{": true, "": false, " \n\t": false, "null": false, "  null \n": false, "{}": false} {
		if got := AccessByResponse(json.RawMessage(out)); got != want {
			t.Errorf("%q: access %v, want %v", out, got, want)
		}
	}
	if !AccessByResponse(UnreadOutput) {
		t.Error("UnreadOutput reads as no access")
	}
}

// A read named for an export or a webhook is held by its name, with or
// without a schema, for any app: an export's answer is the data or a link
// that opens it, and a webhook's is its configuration, where its signing
// secret is kept. A name that only shares letters with them stays a read, and
// so does a read the app's reviewed guide marks read.
func TestAReadNamedForAnExportOrAWebhookIsHeld(t *testing.T) {
	data := json.RawMessage(`{"type":"object","properties":{"data":{"type":"object"}}}`)
	for _, slug := range []string{
		"ACME_GET_EXPORT", "ACME_LIST_EXPORTS", "ACME_GET_CRM_EXPORT_STATUS", "ACME_GET_ACCOUNT_EXPORT_INFO",
		"ACME_LIST_WEBHOOKS", "ACME_GET_WEBHOOK_BY_ID", "ACME_RETRIEVE_WEBHOOK_DETAILS_FOR_OAUTH_CLIENT",
	} {
		for _, o := range []json.RawMessage{nil, data} {
			if (Tool{Toolkit: "acme", Slug: slug, ReadOnly: true, Output: o}).Reads() {
				t.Errorf("%s (schema %v): a read", slug, o != nil)
			}
		}
	}
	for _, slug := range []string{"ACME_GET_EXPORTER_SETTINGS", "ACME_LIST_EXPORTED_FIELDS", "ACME_LIST_HOOK_EVENTS", "ACME_GET_WEBHOOKLESS_STATUS"} {
		if !(Tool{Toolkit: "acme", Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s: no longer a read", slug)
		}
	}
	// The guides mark these read, and each answers the exported file, which the
	// connection service stages behind a presigned link that opens with no
	// sign-in (KIFF's staged-file rule): the guide's mark doesn't lower the
	// hold.
	for _, tl := range [][2]string{{"googledocs", "GOOGLEDOCS_EXPORT_DOCUMENT_AS_PDF"}, {"googledrive", "GOOGLEDRIVE_EXPORT_GOOGLE_WORKSPACE_FILE"}} {
		if !slices.ContainsFunc(guides.Reads(tl[0]), func(r string) bool { return r == tl[1] }) {
			t.Fatalf("%s: the guide no longer marks it read, so this proves nothing", tl[1])
		}
		if (Tool{Toolkit: tl[0], Slug: tl[1], ReadOnly: true}).Reads() {
			t.Errorf("%s: the guide's read mark lets the exported file through as a read", tl[1])
		}
	}
}

// TestTheNameRuleLetsOnlyTheseReviewedReadsThrough pins which reviewed reads
// keep a read against the export and webhook name rule. A guide line that
// marks such a tool a read lowers a hold, so a new one fails here until it is
// read the way a hold is read, and added by name.
func TestTheNameRuleLetsOnlyTheseReviewedReadsThrough(t *testing.T) {
	entries, err := os.ReadDir("../../deploy/guides")
	if err != nil {
		t.Fatal(err)
	}
	var through []string
	for _, e := range entries {
		toolkit, ok := strings.CutSuffix(e.Name(), ".md")
		if !ok || strings.HasPrefix(toolkit, "_") || toolkit == "README" {
			continue
		}
		for _, slug := range guides.Reads(toolkit) {
			if containerName.MatchString(strings.ToLower(slug)) {
				through = append(through, toolkit+" "+slug)
			}
		}
	}
	want := []string{
		"googledocs GOOGLEDOCS_EXPORT_DOCUMENT_AS_PDF",
		"googledrive GOOGLEDRIVE_EXPORT_GOOGLE_WORKSPACE_FILE",
	}
	if !slices.Equal(through, want) {
		t.Fatalf("reviewed reads named for an export or a webhook: %q, want %q", through, want)
	}
}

// A link that carries its own credential hands out access by its shape alone,
// for any app: Zoom's start_url, or a link whose name also names a token, a
// zak, a secret or a password. A plain join link or page link doesn't.
func TestALinkThatCarriesItsOwnCredentialHandsOutAccess(t *testing.T) {
	schema := func(prop string) json.RawMessage {
		return json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"id":{"type":"integer"},"` + prop + `":{"type":"string"}}}}}`)
	}
	for _, prop := range []string{"start_url", "startUrl", "zak_url", "login_token_link", "secret_link", "password_reset_url"} {
		if !AccessByResponse(schema(prop)) {
			t.Errorf("%s: not access", prop)
		}
		if !HandsOutAccess("acme", "ACME_GET_EVENT", schema(prop)) {
			t.Errorf("%s: ACME_GET_EVENT sent as a read", prop)
		}
	}
	for _, prop := range []string{"join_url", "html_url", "web_link", "registration_url", "token_type", "passwordless"} {
		if AccessByResponse(schema(prop)) {
			t.Errorf("%s: read as access", prop)
		}
	}
}
