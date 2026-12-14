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
	for _, slug := range []string{"ZOOM_GET_MEETING_RECORDINGS", "ZOOM_GET_MEETING_TRANSCRIPT", "ZOOM_DOWNLOAD_RECORDING_FILE", "ZOOM_DOWNLOAD_IMPORTED_WHITEBOARD_FILE", "ZOOM_DOWNLOAD_WHITEBOARD_EXPORT", "ZOOM_DOWNLOAD_WHITEBOARD_SESSION_ACTIVITY"} {
		tool := connector.Tool{Toolkit: "zoom", Slug: slug, ReadOnly: true}
		if !(&Server{}).managedUnproved("ten_floor", &tool) {
			t.Errorf("%s: sent as a read on an account without KIFF's mark, though its answer opens the recording or file with no sign-in", slug)
		}
	}
}
