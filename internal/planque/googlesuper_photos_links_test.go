package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Google Super's Photos list and album reads are Google Photos' own Library
// API calls, tagged read-only alike, and answer baseUrl links that stay
// active for 60 minutes with no sign-in. Google Photos' four are held by
// KIFF's pinned rows; under Google Super, on an account without KIFF's mark,
// planque can't take the links out, so they're held too.
func TestAGoogleSuperPhotosListOrAlbumReadIsHeldWithoutKIFFsMark(t *testing.T) {
	for _, slug := range []string{"GOOGLESUPER_LIST_MEDIA_ITEMS", "GOOGLESUPER_SEARCH_MEDIA_ITEMS", "GOOGLESUPER_GET_ALBUM", "GOOGLESUPER_LIST_ALBUMS"} {
		tool := connector.Tool{Toolkit: "googlesuper", Slug: slug, ReadOnly: true}
		if !(&Server{}).managedUnproved("ten_floor", &tool) {
			t.Errorf("%s: sent as a read on an account without KIFF's mark, though its answer carries the photos' no-sign-in baseUrl links", slug)
		}
	}
}
