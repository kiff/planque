package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// heldOrAnswersNoLink says a read sent on an account without KIFF's mark is
// held there, or its answer no longer carries the link.
func heldOrAnswersNoLink(t *testing.T, toolkit, slug, answer string, marks ...string) {
	t.Helper()
	tool := connector.Tool{Toolkit: toolkit, Slug: slug, ReadOnly: true}
	if (&Server{}).managedUnproved("ten_floor", &tool) {
		return
	}
	out, ok := withoutLinks(toolkit, slug, json.RawMessage(answer))
	if !ok {
		t.Fatalf("%s: a JSON answer withheld", slug)
	}
	for _, m := range marks {
		if strings.Contains(strings.ToLower(string(out)), m) {
			t.Errorf("%s: sent as a read without KIFF's mark, and its answer keeps the no-sign-in link (%s): %s", slug, m, out)
		}
	}
}

// Pipedrive's product image read answers each image's public_url, a public
// URL with "a limited lifetime of 7 days" (the tool's own words): anyone
// holding it opens the image with no sign-in for a week.
func TestAPipedriveProductImageReadIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "pipedrive", "PIPEDRIVE_GET_PRODUCT_IMAGES",
		`{"data":{"success":true,"data":{"id":1,"product_id":7,"public_url":"https://pipedrive-files.s3-eu-west-1.amazonaws.com/Product-image-7.png?X-Amz-Signature=abc&X-Amz-Expires=604800","mime_type":"image/png"}},"successful":true}`,
		"x-amz-signature", "amazonaws.com")
}

// WhatsApp's Flow assets read answers each asset's download_url, in Meta's
// reference a CDN link to the Flow's flow.json that opens with no token.
func TestAWhatsAppFlowAssetsReadIsHeldOrAnswersNoLinkWithoutKIFFsMark(t *testing.T) {
	heldOrAnswersNoLink(t, "whatsapp", "WHATSAPP_GET_FLOW_ASSETS",
		`{"data":{"data":[{"name":"flow.json","asset_type":"FLOW_JSON","download_url":"https://scontent.xx.fbcdn.net/m1/v/t0.57323-24/An_Hq0jnfJ?ccb=10-5&oh=00_Ab&oe=65F"}]},"successful":true}`,
		"fbcdn.net")
}
