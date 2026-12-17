package connector

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/kiff/planque/deploy/guides"
)

// kiffRuleMirrors are KIFF's rows above read that sit on a planque guide's
// read and hold nothing: each is above read because it mirrors KIFF's own name
// rule, not because a review found it hands out access. So planque keeps the
// guide's read for them. A new row of this shape fails
// TestKIFFRowsAboveReadOnAGuideReadAreNamed until someone reads the vendor's
// reference and either names it here or gives it hands_out.
var kiffRuleMirrors = map[string]string{
	"QUICKBOOKS_QUERY_PAYMENTS": "money: KIFF's name rule finds a money word in it",
}

// kiffHeldReads are KIFF's reviewed held rows (does: held, no hands_out) that
// sit on a planque guide's read. Each name has no verb KIFF's rules know, so
// KIFF would hold it as unknown and ask every call; a review read the vendor's
// reference, found it hands out nothing, and held it so a Card's count answers
// it. Nothing to hold here, so planque keeps the guide's read for them too.
var kiffHeldReads = map[string]string{
	"ATTIO_PEOPLE_GET_PERSON":                "held: one person record's attribute entries, no token or file (cloud#761)",
	"CLAY_CONTINUE_SEARCH":                   "held: the next page of an existing search, no token or file (cloud#761)",
	"CONFLUENCE_CQL_SEARCH":                  "held: content a CQL query picks, links behind the site's sign-in (cloud#761)",
	"DYNAMICS365_DYNAMICSCRM_GET_ALL_LEADS":  "held: a page of leads, no token or file (cloud#761)",
	"DYNAMICS365_DYNAMICSCRM_GET_A_LEAD":     "held: one lead's fields, no token or file (cloud#761)",
	"DYNAMICS365_WHO_AM_I":                   "held: the signed-in account's own identity, no token or file (cloud#755)",
	"FIGMA_EXTRACT_DESIGN_TOKENS":            "held: colours, type, spacing and effects, no url field (cloud#761)",
	"GOOGLECALENDAR_FREE_BUSY_QUERY":         "held: busy intervals, no event titles, no URL field (cloud#756)",
	"GOOGLESHEETS_BATCH_GET":                 "held: cells only, by Sheets' values.batchGet (cloud#757)",
	"GOOGLESHEETS_VALUES_GET":                "held: cells only, by Sheets' values.get (cloud#757)",
	"GOOGLESUPER_VALUES_GET":                 "held: cells only, by Sheets' values.get (cloud#757)",
	"GOOGLE_MAPS_AUTOCOMPLETE":               "held: public place data, no key or link (cloud#757)",
	"GOOGLE_MAPS_COMPUTE_ROUTE_MATRIX":       "held: public route data, no key or link (cloud#757)",
	"GOOGLE_MAPS_GEOCODE_ADDRESS_WITH_QUERY": "held: public place data, no key or link (cloud#757)",
	"GOOGLE_MAPS_GEOCODE_LOCATION":           "held: public place data, no key or link (cloud#757)",
	"GOOGLE_MAPS_NEARBY_SEARCH":              "held: public place data, no key or link (cloud#757)",
	"GOOGLE_MAPS_TEXT_SEARCH":                "held: public place data, no key or link (cloud#757)",
	"INTERCOM_IDENTIFY_AN_ADMIN":             "held: the connection's own admin and workspace, no token or file (cloud#761)",
	"MONDAY_BOARDS":                          "held: boards' name, state, kind, owners and workspace, no link (cloud#756)",
	"MONDAY_COLUMNS":                         "held: boards' column metadata, no link (cloud#756)",
	"MONDAY_ITEMS_PAGE":                      "held: items' column values, file columns behind the account's sign-in (cloud#756)",
	"SUPABASE_SELECT_FROM_TABLE":             "held: rows of the exposed schemas; auth isn't exposed by default (cloud#759)",
}

func kiffAboveRead(class string) bool { return class != "" && class != "read" }

// Every KIFF row that hands out access holds the tool here, even when it
// reads: planque never answers it without asking.
func TestEveryKIFFHandsOutRowIsHeld(t *testing.T) {
	held := 0
	for toolkit, rows := range kiffRows() {
		for name, r := range rows {
			if r.HandsOut == "" {
				continue
			}
			held++
			if (Tool{Toolkit: toolkit, Slug: name, ReadOnly: true}).Reads() {
				t.Errorf("%s/%s: KIFF's row hands out %s, and planque answers it as a read", toolkit, name, r.HandsOut)
			}
		}
	}
	if held < 60 {
		t.Fatalf("only %d KIFF hands_out rows: is the pin read?", held)
	}
}

// A KIFF row above read on a planque guide's read is either a hold
// (hands_out) or named in kiffRuleMirrors with its reason; nothing else.
func TestKIFFRowsAboveReadOnAGuideReadAreNamed(t *testing.T) {
	entries, err := os.ReadDir("../../deploy/guides")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, e := range entries {
		app, ok := strings.CutSuffix(e.Name(), ".md")
		if !ok || strings.HasPrefix(app, "_") {
			continue
		}
		rows := kiffRows()[app]
		for _, slug := range guides.Reads(app) {
			for name, r := range rows {
				if strings.EqualFold(name, slug) && kiffAboveRead(r.Class) && r.HandsOut == "" {
					found = append(found, name)
				}
			}
		}
	}
	slices.Sort(found)
	named := slices.Sorted(slices.Values(append(slices.Collect(maps.Keys(kiffRuleMirrors)), slices.Collect(maps.Keys(kiffHeldReads))...)))
	if !slices.Equal(found, named) {
		t.Errorf("KIFF rows above read on a guide read, without hands_out:\n got   %v\n named %v", found, named)
	}
	for _, m := range []map[string]string{kiffRuleMirrors, kiffHeldReads} {
		for name, why := range m {
			if why == "" {
				t.Errorf("%s: named without a reason", name)
			}
		}
	}
}

// planque's own entries are only the ones KIFF's rows don't hold yet: one
// KIFF holds is held twice, and the pin's move should take it out.
func TestPlanqueOnlyHoldsAreNamed(t *testing.T) {
	for toolkit, slugs := range reviewedHeld {
		if toolkit != strings.ToLower(toolkit) {
			t.Errorf("%s: toolkits are lower case", toolkit)
		}
		for _, slug := range slugs {
			if kiffHandsOut(toolkit, slug) {
				t.Errorf("%s/%s: KIFF's pinned row holds it; take it out of reviewedHeld", toolkit, slug)
			}
			if (Tool{Toolkit: toolkit, Slug: slug, ReadOnly: true}).Reads() {
				t.Errorf("%s/%s: held, and answered as a read", toolkit, slug)
			}
		}
	}
}

// The pin names the KIFF commit it copies, so a reader can check the bytes.
func TestTheKIFFPinNamesItsCommit(t *testing.T) {
	raw, err := kiffClassFiles.ReadFile("kiffclasses/SOURCE")
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(raw))
	if len(f) < 4 || f[0] != "kiff/cloud" || len(f[len(f)-1]) != 40 {
		t.Errorf("SOURCE should be `kiff/cloud <path> at <40-character sha>`, got %q", raw)
	}
}

// A draft row only raises, as in KIFF, where a draft that hands out access
// asks every call: its hands_out holds the tool here too, alone or beside a
// reviewed row, in either order, and never takes a reviewed row's away.
func TestADraftThatHandsOutAccessHolds(t *testing.T) {
	table := `{"app": "acme-files", "tools": [
		{"name": "ACME_DRAFT_ONLY", "class": "irreversible", "hands_out": "link", "draft": true},
		{"name": "ACME_REVIEWED_THEN_DRAFT", "class": "read"},
		{"name": "ACME_REVIEWED_THEN_DRAFT", "class": "irreversible", "hands_out": "link", "draft": true},
		{"name": "ACME_DRAFT_THEN_REVIEWED", "class": "irreversible", "hands_out": "credential", "draft": true},
		{"name": "ACME_DRAFT_THEN_REVIEWED", "class": "read"},
		{"name": "ACME_REVIEWED_HOLDS", "class": "irreversible", "hands_out": "link"},
		{"name": "ACME_REVIEWED_HOLDS", "class": "read", "draft": true},
		{"name": "ACME_DRAFT_READ", "class": "read", "draft": true}
	]}`
	rows, err := readKiffTables(fstest.MapFS{"kiffclasses/acme-files.json": {Data: []byte(table)}})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"ACME_DRAFT_ONLY": "link", "ACME_REVIEWED_THEN_DRAFT": "link", "ACME_DRAFT_THEN_REVIEWED": "credential",
		"ACME_REVIEWED_HOLDS": "link", "ACME_DRAFT_READ": "",
	} {
		if got := rows["acme_files"][name].HandsOut; got != want {
			t.Errorf("%s: hands_out %q, want %q", name, got, want)
		}
	}
}

// Supabase's signing keys read answers each key's public_jwk, which Supabase
// leaves untyped, and allows HS256, a shared secret. KIFF's row holds it as a
// credential until a live read shows what an HS256 key answers there, and
// planque holds it by the same row.
func TestSupabasesSigningKeysAreHeldUntilProved(t *testing.T) {
	const slug = "SUPABASE_GET_PROJECT_SIGNING_KEYS"
	if !kiffHandsOut("supabase", slug) {
		t.Fatalf("%s: KIFF's pinned row doesn't hand out access", slug)
	}
	if (Tool{Toolkit: "supabase", Slug: slug, ReadOnly: true}).Reads() {
		t.Errorf("%s: sent as a read", slug)
	}
}

// Reads whose pinned KIFF row hands out access: the pin job checks each
// table's bytes, and these name one row per table, so a row that loses its
// hands_out fails a Go test too.
func TestReadsThatHandOutAccessAreHeldByTheirPinnedRow(t *testing.T) {
	for _, c := range []struct{ toolkit, slug, handsOut string }{
		{"clickup", "CLICKUP_GET_TASK", "link"},
		{"github", "GITHUB_CHECK_TOKEN", "credential"},
		{"intercom", "INTERCOM_GET_TICKET", "link"},
		{"qonto", "get_statement", "link"},
		{"qonto", "request_attachment_upload", "link"},
		{"salesforce", "SALESFORCE_RUN_SOQL_QUERY", "credential"},
		{"supabase", "SUPABASE_RUN_READ_ONLY_QUERY", "credential"},
		{"typeform", "TYPEFORM_GET_WEBHOOK", "credential"},
	} {
		if got := kiffRows()[c.toolkit][c.slug].HandsOut; got != c.handsOut {
			t.Errorf("%s/%s: KIFF's pinned row hands out %q, want %q", c.toolkit, c.slug, got, c.handsOut)
		}
		if (Tool{Toolkit: c.toolkit, Slug: c.slug, ReadOnly: true}).Reads() {
			t.Errorf("%s/%s: sent as a read", c.toolkit, c.slug)
		}
	}
}
