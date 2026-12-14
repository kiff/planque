package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Teams, Excel and Outlook answer a file as Microsoft Graph's driveItem, with
// the same @microsoft.graph.downloadUrl as OneDrive's: every one of their
// answers has it taken out, at any depth and in a body answered as text, on
// any account, and the files and their webUrl stay. Each app's reads come from
// KIFF's pinned table (hands_out_unless), so the list follows the pin.
func TestEveryGraphAppsAnswerLosesItsDownloadLink(t *testing.T) {
	asText, _ := json.Marshal(map[string]any{"data": map[string]any{"response_data": oneDriveAnswer}})
	named := map[string][]string{
		"microsoft_teams": {"MICROSOFT_TEAMS_GET_DRIVE_ITEM", "MICROSOFT_TEAMS_LIST_DRIVE_ROOT_CHANGES", "microsoft_teams_list_group_drive_item_children"},
		"excel":           {"EXCEL_GET_DRIVE_ITEM", "EXCEL_GET_WORKBOOK"},
		"outlook":         {"OUTLOOK_GET_DRIVE_ITEM", "OUTLOOK_LIST_MESSAGES"},
	}
	for app, slugs := range named {
		reads := connector.KIFFLinkUnlessSelected(app)
		if len(reads) == 0 {
			t.Errorf("%s: no reads KIFF holds unless the select leaves the link out", app)
		}
		for _, slug := range append(reads, slugs...) {
			for _, answer := range []string{oneDriveAnswer, string(asText)} {
				out, ok := withoutLinks(app, slug, json.RawMessage(answer))
				if !ok {
					t.Fatalf("%s %s: a JSON answer withheld", app, slug)
				}
				noDownloadLink(t, app+" "+slug, out)
			}
		}
	}
}

// A Graph app's tool whose job is the link is held on every call by KIFF's
// pinned row, so its answer, if the owner lets it run, passes whole, as
// OneDrive's do.
func TestAGraphAppsToolHeldForItsLinkPassesWhole(t *testing.T) {
	for app, slugs := range map[string][]string{
		"excel": {"EXCEL_LIST_DRIVE_ITEM_VERSIONS", "EXCEL_LIST_FILES", "EXCEL_SEARCH_FILES"},
	} {
		for _, slug := range slugs {
			if !connector.KIFFHandsOut(app, slug) {
				t.Fatalf("%s: not marked as handing out its link in the pinned table", slug)
			}
			out, ok := withoutLinks(app, slug, json.RawMessage(oneDriveAnswer))
			if !ok || string(out) != oneDriveAnswer {
				t.Fatalf("%s: changed or withheld: %s", slug, out)
			}
		}
	}
}

// What KIFF's rows at cloud 1d8c361 newly hold, and Ashby's referral form
// read, which may create the form: each is held on an account without KIFF's
// mark, though the tool says it only reads.
func TestWhatTheRepinHoldsIsHeldWithoutKIFFsMark(t *testing.T) {
	for _, tool := range []connector.Tool{
		{Toolkit: "ashby", Slug: "ASHBY_GENERATE_REPORT"},
		{Toolkit: "ashby", Slug: "ASHBY_GET_REFERRAL_FORM"},
		{Toolkit: "dropbox", Slug: "DROPBOX_EXPORT_FILE"},
		{Toolkit: "excel", Slug: "EXCEL_EXPORT_WORKBOOK_TO_PDF"},
		{Toolkit: "excel", Slug: "EXCEL_LIST_DRIVE_ITEM_CHILDREN"},
		{Toolkit: "excel", Slug: "EXCEL_LIST_DRIVE_ITEM_VERSIONS"},
		{Toolkit: "excel", Slug: "EXCEL_LIST_FILES"},
		{Toolkit: "excel", Slug: "EXCEL_SEARCH_FILES"},
		{Toolkit: "googlesuper", Slug: "GOOGLESUPER_GET_ALBUM"},
		{Toolkit: "googlesuper", Slug: "GOOGLESUPER_LIST_ALBUMS"},
		{Toolkit: "googlesuper", Slug: "GOOGLESUPER_LIST_MEDIA_ITEMS"},
		{Toolkit: "googlesuper", Slug: "GOOGLESUPER_SEARCH_MEDIA_ITEMS"},
		{Toolkit: "one_drive", Slug: "ONE_DRIVE_GET_FOLLOWED_ITEM"},
		{Toolkit: "one_drive", Slug: "ONE_DRIVE_GET_SHARE"},
		{Toolkit: "one_drive", Slug: "ONE_DRIVE_ONEDRIVE_FIND_FILE"},
		{Toolkit: "whatsapp", Slug: "WHATSAPP_GET_FLOW"},
	} {
		tool.ReadOnly = true
		if !(&Server{}).managedUnproved("ten_floor", &tool) {
			t.Errorf("%s %s: sent as a read on an account without KIFF's mark", tool.Toolkit, tool.Slug)
		}
	}
}
