package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Google Slides' page thumbnail read answers contentUrl, good for 30 minutes,
// which anyone holding it opens as the account that asked, with no sign-in.
// The answer names a URL with no expiry beside it, so the shape rule doesn't
// see it, and the name names no link: on an account without KIFF's mark,
// none of the tools that call it is sent as a read.
func TestASlidesThumbnailReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	schemas := []json.RawMessage{
		nil,
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object"}}}`),
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"contentUrl":{"type":"string"},"width":{"type":"integer"},"height":{"type":"integer"}}}}}`),
	}
	const ten = "ten_floor"
	for _, c := range [][2]string{
		{"googledrive", "GOOGLEDRIVE_GET_PRESENTATION_PAGE_THUMBNAIL"},
		{"googlesuper", "GOOGLESUPER_GET_PRESENTATION_PAGE_THUMBNAIL"},
		{"googlesuper", "GOOGLESUPER_GET_PAGE_THUMBNAIL2"},
	} {
		for i, o := range schemas {
			tool := connector.Tool{Toolkit: c[0], Slug: c[1], ReadOnly: true, Output: o}
			if tool.Reads() {
				t.Errorf("%s (schema %d): counted a read, so it would run with no ask", c[1], i)
			}
		}
	}
}
