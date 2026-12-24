package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/deploy/guides"
)

// refundDesc adds to the stand-in Stripe the two calls a refund takes: the refund, and the read of the charge it's for.
const refundDesc = `"/refunds": {"post": {"operationId": "PostRefunds", "summary": "Create a refund", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
   "charge": {"type": "string", "description": "The id of the charge to refund"}, "amount": {"type": "integer"}, "reason": {"type": "string"}}}}}}}},
  "/charges/{charge}": {"get": {"operationId": "GetChargesCharge", "summary": "Read a charge", "parameters": [{"name": "charge", "in": "path", "required": true, "schema": {"type": "string"}}],
   "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "object", "properties": {"id": {"type": "string"}, "amount": {"type": "integer"}, "currency": {"type": "string"}}}}}}}}},
  `

// Somebody whose Stripe is connected by their own key has refunds done on that key, asked for as Stripe's guide says it. Coach
// had asked them to sign in at Stripe a second time.
func TestARefundGoesOnThePersonsOwnKey(t *testing.T) {
	e, v := stripeShop(t)
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+refundDesc, 1)
	charge := map[string]any{"charge": map[string]any{"path": "charge", "type": "string", "required": true}}
	guide, _, _ := guides.Adapted("stripe")
	for _, says := range []string{"**The Stripe the account already has comes first,**", "**On a key, `PostRefunds`:**", "**On a sign-in, in test mode:**", "Say so before you ask for a key, and that a key can", "`GetChargesCharge`", "`unit_lookup`",
		"Leave the link out of the answers to pick from", "One that's connected has its mode", "say whether it's test or real"} {
		if !strings.Contains(guide, says) {
			t.Errorf("the guide doesn't say %q", says)
		}
	}
	st, out := e.askAPIGrant(v, []map[string]any{
		{"tool": "GetChargesCharge", "name": "read_charge", "title": "Read a payment", "read_only": true, "fixed_arguments": map[string]any{}, "arguments": charge},
		{"tool": "PostRefunds", "name": "refund_payment", "title": "Refund a payment",
			"amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2, "resource_argument": "charge",
			"unit_lookup": map[string]any{"tool": "read_charge", "argument": "charge", "path": "currency"},
			"arguments":   map[string]any{"charge": charge["charge"], "amount": map[string]any{"path": "amount", "type": "integer", "required": true}}},
	}, nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	if st, out := e.giveKey(out["id"].(string), out["digest"].(string), v.key); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("key: %d %v", st, out)
	}
	for _, name := range []string{"read_charge", "refund_payment"} {
		if _, ok := e.kiff.Connection(tenant, name); !ok {
			t.Errorf("%s isn't in KIFF", name)
		}
	}
}

// A refund with no amount isn't sent, also where whoever asked for the tool left its amount optional: to Stripe it's the whole
// charge, and the Card counts what's given. Any tool whose amount is counted is held to it.
func TestARefundWithNoAmountIsNotSent(t *testing.T) {
	refund := ToolRequest{Tool: "PostRefunds", Name: "refund_payment", AmountArg: "amount", Arguments: map[string]Argument{
		"charge": {Path: "charge", Type: "string", Required: true}, "amount": {Path: "amount", Type: "integer"}, "reason": {Path: "reason", Type: "string"}}}
	if raw, err := refund.vendorArgs(map[string]any{"charge": "ch_1"}); err == nil || !strings.Contains(err.Error(), "amount is required") {
		t.Fatalf("no amount: %s %v", raw, err)
	}
	if raw, err := refund.vendorArgs(map[string]any{"charge": "ch_1", "amount": json.Number("500")}); err != nil || string(raw) != `{"amount":500,"charge":"ch_1"}` {
		t.Fatalf("with one, and no reason: %s %v", raw, err)
	}
}

// A refund's request reads its charge's currency. The operation asks for that, by its address, before anybody gives a key.
func TestARefundsCurrencyIsReadWhateverIsNamed(t *testing.T) {
	e, v := stripeShop(t)
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+refundDesc, 1)
	charge := map[string]any{"path": "charge", "type": "string", "required": true}
	for name, change := range map[string]func(m map[string]any){
		"named":     func(m map[string]any) { m["resource_argument"] = "charge" },
		"not named": func(map[string]any) {},
		"under another name": func(m map[string]any) {
			m["arguments"] = map[string]any{"which": charge, "amount": map[string]any{"path": "amount", "type": "integer", "required": true}}
		},
		"with no argument for it": func(m map[string]any) {
			m["fixed_arguments"] = map[string]any{"charge": "ch_1"}
			m["arguments"] = map[string]any{"amount": map[string]any{"path": "amount", "type": "integer", "required": true}}
		},
	} {
		m := map[string]any{"tool": "PostRefunds", "name": "refund_payment", "title": "Refund a payment", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2,
			"arguments": map[string]any{"charge": charge, "amount": map[string]any{"path": "amount", "type": "integer", "required": true}}}
		change(m)
		if st, out := e.askAPIGrant(v, []map[string]any{m}, nil); st != 400 || !strings.Contains(mustJSONString(out), "names no unit_lookup") {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
}
