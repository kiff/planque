package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// A OneDrive answer as Microsoft Graph gives a driveItem list: each file with
// @microsoft.graph.downloadUrl (no sign-in, about an hour), one with the older
// @content.downloadUrl, one flattened as content.downloadUrl, and one renamed
// with _ or - (download_url), beside the
// file's own webUrl, which needs a sign-in and stays.
const oneDriveAnswer = `{"data":{"value":[
{"id":"1","name":"plan.docx","webUrl":"https://contoso-my.sharepoint.com/plan.docx","@microsoft.graph.downloadUrl":"https://contoso-my.sharepoint.com/download.aspx?tempauth=AAA"},
{"id":"2","name":"old.xlsx","@content.downloadUrl":"https://contoso-my.sharepoint.com/download.aspx?tempauth=BBB"},
{"id":"3","name":"flat.pdf","content.downloadUrl":"https://contoso-my.sharepoint.com/download.aspx?tempauth=CCC","children":[{"id":"4","@Microsoft.Graph.DownloadUrl":"https://contoso-my.sharepoint.com/download.aspx?tempauth=DDD"}]},
{"id":"5","name":"renamed.txt","download_url":"https://contoso-my.sharepoint.com/download.aspx?tempauth=EEE","content":{"download-url":"https://contoso-my.sharepoint.com/download.aspx?tempauth=FFF"}}]},
"successful":true}`

func noDownloadLink(t *testing.T, tool string, out json.RawMessage) {
	t.Helper()
	s := strings.ToLower(string(out))
	for _, bad := range []string{"downloadurl", "download_url", "download-url", "tempauth"} {
		if strings.Contains(s, bad) {
			t.Errorf("%s: a download link survives (%s): %s", tool, bad, out)
		}
	}
}

// Each of the reads KIFF holds unless the call's select leaves the link out
// (the pinned table's hands_out_unless, so the list follows KIFF's pin): every
// download link goes, at any depth, and the files and their webUrl stay.
func TestEachOneDriveItemReadAnswersNoDownloadLink(t *testing.T) {
	reads := connector.KIFFLinkUnlessSelected("one_drive")
	if len(reads) != 16 {
		t.Fatalf("%d OneDrive reads in the pinned table, want 16: %v", len(reads), reads)
	}
	for _, slug := range reads {
		t.Run(slug, func(t *testing.T) {
			out, ok := withoutLinks("one_drive", slug, asked{look: true}, json.RawMessage(oneDriveAnswer))
			if !ok {
				t.Fatal("a JSON answer withheld")
			}
			noDownloadLink(t, slug, out)
			if !strings.Contains(string(out), `"name":"plan.docx"`) || !strings.Contains(string(out), "https://contoso-my.sharepoint.com/plan.docx") {
				t.Fatalf("the files or their webUrl went too: %s", out)
			}
		})
	}
}

// Any other OneDrive read is stripped too: a read whose select names
// downloadUrl answers it (KIFF's hands_out_when), and its body may come as text.
func TestAnyOtherOneDriveReadAnswersNoDownloadLink(t *testing.T) {
	asText, _ := json.Marshal(map[string]any{"data": map[string]any{"response_data": oneDriveAnswer}})
	for _, slug := range []string{"ONE_DRIVE_GET_DRIVE", "ONE_DRIVE_LIST_RECENT_ITEMS", "one_drive_get_item"} {
		for _, answer := range []string{oneDriveAnswer, string(asText)} {
			out, ok := withoutLinks("One_Drive", slug, asked{look: true}, json.RawMessage(answer))
			if !ok {
				t.Fatalf("%s: a JSON answer withheld", slug)
			}
			noDownloadLink(t, slug, out)
		}
	}
}

// A tool whose job is the link (a download, a share, a version list), which
// KIFF's pinned rows mark as handing it out, is held instead: its answer, if
// the owner lets it run, is passed on whole. No other app's answer is touched.
func TestAOneDriveToolHeldForItsLinkAndOtherAppsPassAsTheyCame(t *testing.T) {
	for _, slug := range []string{"ONE_DRIVE_DOWNLOAD_FILE", "ONE_DRIVE_CREATE_LINK", "ONE_DRIVE_GET_ITEM_VERSIONS",
		// Held on every call since cloud 1d8c361: a followed item, a share
		// and a found file answer the link whatever the select says.
		"ONE_DRIVE_GET_FOLLOWED_ITEM", "ONE_DRIVE_GET_SHARE", "ONE_DRIVE_ONEDRIVE_FIND_FILE"} {
		if !connector.KIFFHandsOut("one_drive", slug) {
			t.Fatalf("%s: not marked as handing out its link in the pinned table", slug)
		}
		out, ok := withoutLinks("one_drive", slug, asked{look: true}, json.RawMessage(oneDriveAnswer))
		if !ok || string(out) != oneDriveAnswer {
			t.Fatalf("%s: changed or withheld: %s", slug, out)
		}
	}
	for _, other := range [][2]string{{"googledrive", "GOOGLEDRIVE_LIST_FILES"}, {"dropbox", "DROPBOX_LIST_FOLDER"}, {"gmail", "GMAIL_GET_ATTACHMENT"}} {
		out, ok := withoutLinks(other[0], other[1], asked{look: true}, json.RawMessage(oneDriveAnswer))
		if !ok || string(out) != oneDriveAnswer {
			t.Fatalf("%s: changed or withheld: %s", other[1], out)
		}
	}
	if _, ok := withoutLinks("one_drive", "ONE_DRIVE_ONEDRIVE_LIST_ITEMS", asked{look: true}, json.RawMessage(`@microsoft.graph.downloadUrl: https://x/download.aspx?tempauth=E`)); ok {
		t.Fatal("an answer that isn't JSON was passed on")
	}
}
