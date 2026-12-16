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
