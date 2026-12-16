package planque

import "testing"

// Canva's design, page, asset, folder and brand template reads answer each
// item's thumbnail as a URL that, in Canva's Connect reference, "expires after
// 15 minutes" and "includes a query string that's required for retrieving
// the thumbnail": a picture of the account's design that anyone holding it
// opens with no sign-in. As with Airtable's and Notion's hosted files and
// Google's picture links, the link is taken out of the answer, and the rest
// (the title, the sizes, the edit and view URLs that open only for the
// signed-in requester) stays.
const canvaAnswer = `{"design":{"id":"DAFVztcvd9z","title":"Q1 board deck",` +
	`"thumbnail":{"width":595,"height":335,"url":"https://document-export.canva.com/Vczz9/zF9vzVtdADc/2/thumbnail/0001.png?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=abc"},` +
	`"urls":{"edit_url":"https://www.canva.com/api/design/x/edit","view_url":"https://www.canva.com/api/design/x/view"}}}`

func TestACanvaReadPassesOnNoThumbnailLink(t *testing.T) {
	noLinkSurvives(t, "canva", canvaAnswer,
		[]string{"Q1 board deck", `"width":595`, "https://www.canva.com/api/design/x/edit"},
		[]string{"document-export.canva.com", "X-Amz-Signature"},
		"CANVA_FETCH_DESIGN_METADATA_AND_ACCESS_INFORMATION", "CANVA_LIST_USER_DESIGNS", "CANVA_LIST_DESIGN_PAGES_WITH_PAGINATION",
		"CANVA_RETRIEVE_ASSET_METADATA_BY_ID", "CANVA_LIST_FOLDER_ITEMS_BY_TYPE_WITH_SORTING", "CANVA_RETRIEVE_CANVA_ENTERPRISE_BRAND_TEMPLATE_METADATA")
}

// Any other Canva host goes only when its link carries a signature in its
// query: a signed www.canva.com thumbnail is taken out, the same link
// unsigned stays, and so do a signed link on a host that isn't Canva's and a
// host that only ends in "canva.com". Plants: the signature loop out leaves
// the signed Canva links in; the Canva host check out takes the others'.
func TestACanvaLinkOffItsExportHostsGoesOnlyWhenSigned(t *testing.T) {
	drop := hostedFileLink("canva")
	for _, c := range []struct {
		link string
		gone bool
	}{
		{"https://www.canva.com/design/DAF/thumbnail.png?X-Amz-Signature=abc&X-Amz-Expires=900", true},
		{"https://media.canva.com/x/y.png?Signature=abc", true},
		{"https://canva.com/x.png?x-goog-signature=abc", true},
		{"https://www.canva.com/design/DAF/thumbnail.png", false},
		{"https://www.canva.com/api/design/x/edit?ui=1", false},
		{"https://cdn.example.com/x.png?X-Amz-Signature=abc", false},
		{"https://notcanva.com/x.png?X-Amz-Signature=abc", false},
	} {
		if got := drop("url", c.link); got != c.gone {
			t.Errorf("%s: taken out %v, want %v", c.link, got, c.gone)
		}
	}
}
