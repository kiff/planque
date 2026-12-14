package planque

import "testing"

// Pipedrive's product images answer a 7-day public image link, and WhatsApp's
// Flow assets a CDN link to the Flow's JSON; both open with no sign-in. Each
// is held on an account without KIFF's mark and left to KIFF on a marked one.
func TestPipedriveProductImagesAndWhatsAppFlowAssetsGoOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "pipedrive", "PIPEDRIVE_GET_PRODUCT_IMAGES")
	heldOnlyWhereKIFFAsks(t, "whatsapp", "WHATSAPP_GET_FLOW_ASSETS")
}
