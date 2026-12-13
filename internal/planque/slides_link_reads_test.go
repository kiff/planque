package planque

import "testing"

// Google Slides' presentations.get and presentations.pages.get answer each
// page whole, and a page's picture fill carries contentUrl: a 30-minute link
// that, as Google's Slides API reference puts it, lets anyone with it access
// the picture as the requester. The read hands out that link, so it goes
// only where KIFF asks.
func TestAGoogleSuperPresentationGetGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "googlesuper", "GOOGLESUPER_PRESENTATIONS_GET", "GOOGLESUPER_PRESENTATIONS_PAGES_GET")
}
