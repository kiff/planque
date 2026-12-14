package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Microsoft Teams, Excel and Outlook serve Microsoft Graph's driveItem reads
// under their own names, tagged read-only, and a driveItem carries
// @microsoft.graph.downloadUrl: no sign-in, about an hour. OneDrive's answers
// have it taken out; under these three names it passes as it came, and the
// read is sent on an account without KIFF's mark. Each read must either be
// held there or answer no download link.
func driveItemReadsAnswerNoLinkOrAreHeld(t *testing.T, toolkit string, slugs ...string) {
	t.Helper()
	for _, slug := range slugs {
		tool := connector.Tool{Toolkit: toolkit, Slug: slug, ReadOnly: true}
		if (&Server{}).managedUnproved("ten_floor", &tool) {
			continue
		}
		out, ok := withoutLinks(toolkit, slug, json.RawMessage(oneDriveAnswer))
		if !ok {
			t.Errorf("%s: a JSON answer withheld", slug)
			continue
		}
		s := strings.ToLower(string(out))
		for _, bad := range []string{"downloadurl", "download_url", "download-url", "tempauth"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s %s: sent as a read without KIFF's mark, and its answer keeps a no-sign-in download link (%s)", toolkit, slug, bad)
				break
			}
		}
	}
}

func TestATeamsDriveItemReadAnswersNoDownloadLinkOrIsHeld(t *testing.T) {
	driveItemReadsAnswerNoLinkOrAreHeld(t, "microsoft_teams",
		"MICROSOFT_TEAMS_GET_DRIVE_ITEM", "MICROSOFT_TEAMS_GET_DRIVE_ITEM_BY_PATH", "MICROSOFT_TEAMS_GET_SITE_DRIVE_ITEM",
		"MICROSOFT_TEAMS_LIST_DRIVE_FOLDER_CHILDREN", "MICROSOFT_TEAMS_LIST_DRIVE_ITEM_CHILDREN",
		"MICROSOFT_TEAMS_LIST_GROUP_DRIVE_ITEM_CHILDREN", "MICROSOFT_TEAMS_LIST_DRIVE_ROOT_CHANGES")
}

func TestAnExcelDriveItemReadAnswersNoDownloadLinkOrIsHeld(t *testing.T) {
	driveItemReadsAnswerNoLinkOrAreHeld(t, "excel",
		"EXCEL_GET_DRIVE_ITEM", "EXCEL_LIST_DRIVE_ITEM_CHILDREN", "EXCEL_LIST_DRIVE_ITEM_VERSIONS", "EXCEL_LIST_FILES")
}

func TestAnOutlookDriveItemReadAnswersNoDownloadLinkOrIsHeld(t *testing.T) {
	driveItemReadsAnswerNoLinkOrAreHeld(t, "outlook", "OUTLOOK_GET_DRIVE_ITEM")
}
