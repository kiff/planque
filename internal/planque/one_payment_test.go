package planque

import (
	"encoding/json"
	"strconv"
	"testing"
)

const onePayment = `{"id":"ch_1","object":"charge","amount":25000,"currency":"eur","amount_captured":25000,"disputed":false,"billing_details":{"name":"Anna"},"receipt_url":"https://pay.stripe.com/receipts/acct_1/ch_1/rcpt","refunds":{"object":"list","url":"/v1/charges/ch_1/refunds"},"payment_method_details":{"type":"card","card":{"brand":"visa","last4":"4242","fingerprint":"Xt5EWLLDS7FJjR1c"}}}`

// Invariant: one payment looked at by its id is cut as the list of them is, whichever way Stripe was joined
// Category: exfiltration
// Attack: the look by an id is named otherwise than the list's, so its receipt's link or its card's fingerprint stays
// Refused: both are out, and what tells the payment and who paid stays
func TestOnePaymentIsCutAsTheListOfThemIs(t *testing.T) {
	s := &Server{}
	own := &Grant{Request: Request{Server: stripeServer}}
	pinned := func(op string) ToolRequest {
		return ToolRequest{Tool: stripeRead, Name: "look", Fixed: map[string]json.RawMessage{stripeOperation: json.RawMessage(strconv.Quote(op))}}
	}
	broad := ToolRequest{Tool: stripeRead, Name: stripeRead}
	keep, bad := append([]string{"25000"}, paidKeeps...), []string{"ch_1/rcpt", "Xt5EWLLDS7FJjR1c"}
	for _, c := range []struct {
		name string
		g    *Grant
		tool ToolRequest
		args string
	}{
		{"narrowed to it", own, pinned("GetChargesCharge"), `{"charge":"ch_1"}`},
		{"not narrowed", own, broad, `{"stripe_api_operation_id":"GetChargesCharge"}`},
		{"its name in lower case", own, broad, `{"stripe_api_operation_id":"getchargescharge"}`},
		{"by a key", &Grant{Request: Request{Kind: KindAPIKey, API: &APIRequest{Base: "https://api.stripe.com"}, CatalogEntry: StripeEntry}}, ToolRequest{Tool: "GetChargesCharge", Name: "payment"}, `{"charge":"ch_1"}`},
	} {
		for _, look := range []bool{true, false} {
			for how, res := range waysToSay(onePayment) {
				out, _ := json.Marshal(s.wayOutOf(c.g, GrantedTool{ToolRequest: c.tool}, asked{look: look, args: json.RawMessage(c.args)}).leaves(res))
				left(t, c.name+", "+how, string(out), keep, bad)
			}
		}
	}
	for _, look := range []bool{true, false} {
		out, _ := withoutLinks("stripe", "STRIPE_RETRIEVE_CHARGE", asked{look: look}, json.RawMessage(`{"data":`+onePayment+`}`))
		left(t, "through the connection service", string(out), keep, bad)
	}
}
