package planque

import (
	"encoding/json"
	"strings"
	"testing"
)

// shopDesc is four of Stripe's calls in its published description's own shape (their fields' names are its), and a
// proxy's, whose input is itself a request.
const shopDesc = `{
 "openapi": "3.0.3",
 "info": {"title": "Shop API"},
 "security": [{"apiKey": []}],
 "components": {"securitySchemes": {"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"}}},
 "paths": {
  "/payment_intents": {"post": {"operationId": "PostPaymentIntents", "summary": "Take a payment", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "required": ["amount", "currency"], "properties": {
   "amount": {"type": "integer"}, "currency": {"type": "string"}, "payment_method": {"type": "string"}, "capture_method": {"type": "string"}, "return_url": {"type": "string"}, "error_on_requires_action": {"type": "boolean"}}}}}}}},
  "/invoices": {"post": {"operationId": "PostInvoices", "summary": "Make an invoice", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
   "customer": {"type": "string"}, "collection_method": {"type": "string"}, "from_invoice": {"type": "object", "properties": {"action": {"type": "string"}, "invoice": {"type": "string"}}}}}}}}}},
  "/checkout/sessions": {"post": {"operationId": "PostCheckoutSessions", "summary": "Open a checkout", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
   "success_url": {"type": "string"}, "cancel_url": {"type": "string"}, "payment_intent_data": {"type": "object", "properties": {"capture_method": {"type": "string"}}}}}}}}}},
  "/payment_links": {"post": {"operationId": "PostPaymentLinks", "summary": "Make a payment link", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
   "after_completion": {"type": "object", "properties": {"redirect": {"type": "object", "properties": {"url": {"type": "string"}}}}}, "payment_method_collection": {"type": "string"}, "missing_payment_method": {"type": "string"}}}}}}}},
  "/proxy": {"post": {"operationId": "PostProxy", "summary": "Send any request", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
   "request": {"type": "object", "properties": {"httpMethod": {"type": "string"}, "url": {"type": "string"}, "body": {"type": "string"}}}}}}}}}}
 }
}`

// A person gives their own key to have a payment taken: it's listed for KIFF the minute the key is in, with the others
// whose fields merely end in "method", "url" or "action". They were left out of planque's own list, so the connection
// ended with "no tool named take_deposit; it lists:" and nothing after.
func TestAPaymentOnThePersonsOwnKeyIsConnected(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	v.desc = shopDesc
	e.enrol()
	tools := []map[string]any{
		{"tool": "PostPaymentIntents", "name": "take_deposit", "title": "Take a payment", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2},
		{"tool": "PostInvoices", "name": "make_invoice", "title": "Make an invoice"},
		{"tool": "PostCheckoutSessions", "name": "open_checkout", "title": "Open a checkout"},
		{"tool": "PostPaymentLinks", "name": "make_link", "title": "Make a payment link"},
	}
	st, out := e.askAPIGrant(v, tools, nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	if st, out := e.giveKey(out["id"].(string), out["digest"].(string), v.key); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("key: %d %v", st, out)
	}
	for _, name := range []string{"take_deposit", "make_invoice", "open_checkout", "make_link"} {
		if _, ok := e.kiff.Connection(tenant, name); !ok {
			t.Errorf("%s isn't in KIFF", name)
		}
	}
}

// One that takes a request as its input can call anything: it's refused when it's asked for, before anybody gives a key.
func TestAProxyOnAPersonsOwnKeyIsRefusedBeforeTheKey(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	v.desc = shopDesc
	e.enrol()
	st, out := e.askAPIGrant(v, []map[string]any{{"tool": "PostProxy", "name": "send_any", "title": "Send any request"}}, nil)
	if st != 400 || !strings.Contains(mustJSONString(out), "picks the operation it calls") {
		t.Fatalf("a proxy: %d %v", st, out)
	}
}

func TestADescribedCallIsOpenOnlyWhenItsInputIsARequest(t *testing.T) {
	for name, c := range map[string]struct {
		schema, fixed string
		held          bool
	}{
		"a payment":                      {`{"properties":{"payment_method":{},"return_url":{},"action":{}}}`, `{}`, false},
		"a method, and an address apart": {`{"properties":{"method":{},"after":{"properties":{"url":{}}}}}`, `{}`, false},
		"a request":                      {`{"properties":{"method":{},"url":{}}}`, `{}`, true},
		"one in a list":                  {`{"properties":{"calls":{"type":"array","items":{"properties":{"verb":{},"path":{}}}}}}`, `{}`, true},
		"one half fixed":                 {`{"properties":{"method":{},"url":{}}}`, `{"method":"GET"}`, true},
		"one fixed whole":                {`{"properties":{"method":{},"url":{}}}`, `{"method":"GET","url":"/a"}`, false},
		"one that can't be read":         {`{"properties":{"a":{"$ref":"#/x"}}}`, `{}`, true},
	} {
		var fixed map[string]json.RawMessage
		_ = json.Unmarshal([]byte(c.fixed), &fixed)
		if got := broadOpen(false, true, ToolRequest{Tool: "x", Fixed: fixed}, json.RawMessage(c.schema)); got != c.held {
			t.Errorf("%s: held %v, want %v", name, got, c.held)
		}
	}
	// A server that lists what it likes is still read by how its fields' names end.
	if !broadOpen(false, false, ToolRequest{Tool: "x"}, json.RawMessage(`{"properties":{"http_method":{},"api_path":{}}}`)) {
		t.Error("a server's broad tool is let through")
	}
}
