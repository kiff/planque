package connector

import "testing"

// Zoom's recordings list hands out each recording's play passcode, and a
// whiteboard's read its preview and share links: both are held, under either
// spelling of the toolkit, and never answered as reads. KIFF's pinned rows
// hold them now (zoom.json), so this pins the pinned copy, not reviewedHeld.
func TestZoomsRecordingsListAndWhiteboardReadAreHeld(t *testing.T) {
	for _, slug := range []string{"ZOOM_LIST_ALL_RECORDINGS", "ZOOM_GET_WHITEBOARD"} {
		for _, toolkit := range []string{"zoom", "ZOOM"} {
			if !reviewedWrite(toolkit, slug) {
				t.Errorf("reviewedWrite(%q, %s) = false: it hands out access", toolkit, slug)
			}
			if (Tool{Toolkit: toolkit, Slug: slug, ReadOnly: true}).Reads() {
				t.Errorf("%s/%s: answered as a read", toolkit, slug)
			}
		}
	}
	// Zoom's other reads stay reads.
	if !(Tool{Toolkit: "zoom", Slug: "ZOOM_LIST_MEETINGS", ReadOnly: true}).Reads() {
		t.Error("ZOOM_LIST_MEETINGS: no longer a read")
	}
}
