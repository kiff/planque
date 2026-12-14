package planque

import (
	"encoding/json"
	"testing"
)

// pinnedLinkFloor: stripe_api_read pinned to op answers a link anyone can
// open (an invoice's hosted page and PDF, a charge's receipt), as KIFF's
// reviewed twin of it says (hands_out: link, asked on each call). Where
// KIFF doesn't ask on each call (an account without K4), planque's reviewed
// row doesn't serve it as a plain read.
func pinnedLinkFloor(t *testing.T, op string) {
	t.Helper()
	tr := ToolRequest{Tool: stripeRead, ReadOnly: true, Fixed: map[string]json.RawMessage{
		stripeOperation: json.RawMessage(`"` + op + `"`), "livemode": json.RawMessage(`false`)}}
	schema := json.RawMessage(`{"type":"object","properties":{"stripe_api_operation_id":{"type":"string"},"parameters":{"type":"object"}}}`)
	if why := (&Server{}).moneyFloor("ten", stripeServer, tr, schema, true); why == "" {
		t.Errorf("stripe_api_read pinned to %s is served with no K4, so no layer asks before its link goes out", op)
	}
}

func TestAPinnedInvoiceReadIsntServedWhereNoLayerAsks(t *testing.T) {
	pinnedLinkFloor(t, stripeListInvoices)
}

func TestAPinnedChargeReadIsntServedWhereNoLayerAsks(t *testing.T) {
	pinnedLinkFloor(t, stripeGetCharge)
}
