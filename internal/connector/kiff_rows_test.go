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
				if strings.EqualFold(name, slug) && kiffAboveRead(r.Class) && r.HandsOut == "" && !r.onlyLooks {
					found = append(found, name)
				}
			}
		}
	}
	slices.Sort(found)
	named := slices.Sorted(slices.Values(append(slices.Collect(maps.Keys(kiffRuleMirrors)), slices.Collect(maps.Keys(kiffHeldReads))...)))
	// One KIFF's table says only looks is no longer held above read, whatever its row's class.
	named = slices.DeleteFunc(named, func(name string) bool {
		for _, rows := range kiffRows() {
			if rows[name].onlyLooks {
				return true
			}
		}
		return false
	})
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

// A tool whose row says where in its answer its link is hands none out here, on KIFF's list of looks or not: KIFF lists one
// only once this holds. A key it hands out holds it still, and so do a draft nobody reviewed and a row that says no place.
func TestAToolThatOnlyLooksHandsNoLinkOut(t *testing.T) {
	table := `{"app": "acme-files", "only_looks": {"read": "Read on a day.", "tools": ["ACME_GET_FILE", "ACME_GET_PDF", "ACME_GET_KEY", "ACME_DRAFT", "ACME_GET_PAGE"]}, "tools": [
		{"name": "ACME_GET_FILE", "class": "irreversible", "hands_out": "link", "link_in": ["download_url"]},
		{"name": "ACME_GET_PDF", "class": "irreversible", "hands_out": "link", "link_signed": true},
		{"name": "ACME_GET_PAGE", "class": "irreversible", "hands_out": "link"},
		{"name": "ACME_GET_KEY", "class": "irreversible", "hands_out": "credential"},
		{"name": "ACME_DRAFT", "class": "irreversible", "hands_out": "link", "draft": true},
		{"name": "ACME_NOT_LISTED_YET", "class": "irreversible", "hands_out": "link", "link_signed": true},
		{"name": "ACME_NOT_LISTED_DRAFT", "class": "irreversible", "hands_out": "link", "link_in": ["url"], "draft": true},
		{"name": "ACME_NOT_LISTED_KEY", "class": "irreversible", "hands_out": "credential", "link_in": ["url"]},
		{"name": "ACME_SHARE_FILE", "class": "irreversible", "hands_out": "link"}
	]}`
	rows, err := readKiffTables(fstest.MapFS{"kiffclasses/acme-files.json": {Data: []byte(table)}})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"ACME_GET_FILE": "", "ACME_GET_PDF": "", "ACME_GET_PAGE": "link", "ACME_GET_KEY": "credential", "ACME_DRAFT": "link", "ACME_SHARE_FILE": "link",
		"ACME_NOT_LISTED_YET": "", "ACME_NOT_LISTED_DRAFT": "link", "ACME_NOT_LISTED_KEY": "credential"} {
		if got := rows["acme_files"][name].HandsOut; got != want {
			t.Errorf("%s: hands_out %q, want %q", name, got, want)
		}
	}
}

// Invariant: a link a draft says of a tool holds it, whatever place its reviewed row names
// Category: authority
// Attack: a reviewed row hands out nothing and still names a field; a draft beside it says the tool hands out a link, and the
// place named clears it
// Refused: the tool is held, in either order, in one table or two; the reviewed row's own link still goes
func TestADraftsLinkHoldsBesideAReviewedPlace(t *testing.T) {
	const reviewed, draft = `{"name":"T","class":"read","link_in":["url"]}`, `{"name":"T","hands_out":"link","draft":true}`
	const link = `{"name":"T","class":"irreversible","hands_out":"link","link_in":["url"]}`
	table := func(rows string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(`{"app":"acme","tools":[` + rows + `]}`)}
	}
	for name, files := range map[string]fstest.MapFS{
		"beside it":                    {"kiffclasses/a.json": table(reviewed + "," + draft)},
		"before it":                    {"kiffclasses/a.json": table(draft + "," + reviewed)},
		"in a second":                  {"kiffclasses/a.json": table(reviewed), "kiffclasses/b.json": table(draft)},
		"beside a link that goes":      {"kiffclasses/a.json": table(link + "," + draft)},
		"before a link that goes":      {"kiffclasses/a.json": table(draft + "," + link)},
		"in a second, over that link":  {"kiffclasses/a.json": table(link), "kiffclasses/b.json": table(draft)},
		"in a first, before that link": {"kiffclasses/a.json": table(draft), "kiffclasses/b.json": table(link)},
	} {
		rows, err := readKiffTables(files)
		if err != nil {
			t.Fatal(err)
		}
		if r := rows["acme"]["T"]; r.HandsOut != kiffLink || r.linkGoes {
			t.Errorf("%s: hands out %q, goes %v", name, r.HandsOut, r.linkGoes)
		}
	}
	rows, err := readKiffTables(fstest.MapFS{"kiffclasses/a.json": table(link)})
	if r := rows["acme"]["T"]; err != nil || r.HandsOut != "" || !r.linkGoes {
		t.Errorf("a reviewed link, alone: %+v %v", r, err)
	}
}
