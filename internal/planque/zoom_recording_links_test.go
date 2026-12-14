package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Zoom's meeting recordings answer a play_url beside the recording's
// passcode "to be used in the URL", and on request "the JWT token to download
// the meeting's recording"; its transcript read and its file downloads
// answer the file as the connection service's presigned URL. On an account
// without KIFF's mark, each is held: planque can't take the link out.
func TestAZoomRecordingOrDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	for _, slug := range []string{"ZOOM_GET_MEETING_RECORDINGS", "ZOOM_GET_MEETING_TRANSCRIPT", "ZOOM_DOWNLOAD_RECORDING_FILE", "ZOOM_DOWNLOAD_IMPORTED_WHITEBOARD_FILE"} {
		tool := connector.Tool{Toolkit: "zoom", Slug: slug, ReadOnly: true}
		if !(&Server{}).managedUnproved("ten_floor", &tool) {
			t.Errorf("%s: sent as a read on an account without KIFF's mark, though its answer opens the recording or file with no sign-in", slug)
		}
	}
}

// KIFF's rows mark these reads as handing out a link (kiff/cloud#634, #636,
// #637), and planque reads the same rows from its pin: until the pin holds
// them, an account without KIFF's mark sends them as plain reads.
func TestKIFFsMarkedLinkReadsAreHeldWithoutTheMark(t *testing.T) {
	for _, c := range [][2]string{
		{"github", "GITHUB_GET_GIST"}, {"github", "GITHUB_GET_GIST_REVISION"}, {"notion", "NOTION_GET_PAGE_MARKDOWN"},
		{"zendesk", "ZENDESK_GET_TICKET_COMMENTS"}, {"zendesk", "ZENDESK_GET_REQUEST_COMMENTS"}, {"zendesk", "ZENDESK_GET_REQUESTS_COMMENT"},
		{"googlephotos", "GOOGLEPHOTOS_LIST_MEDIA_ITEMS"}, {"googlephotos", "GOOGLEPHOTOS_SEARCH_MEDIA_ITEMS"},
		{"googlephotos", "GOOGLEPHOTOS_GET_ALBUM"}, {"googlephotos", "GOOGLEPHOTOS_LIST_ALBUMS"},
	} {
		tool := connector.Tool{Toolkit: c[0], Slug: c[1], ReadOnly: true}
		if !(&Server{}).managedUnproved("ten_floor", &tool) {
			t.Errorf("%s: KIFF's rows hold it, and planque sends it as a read on an account without the mark", c[1])
		}
	}
}
