package planque

import (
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
   "amount": {"type": "integer"}, "currency": {"type": "string"}, "payment_method": {"type": "string"}, "capture_method": {"type": "string"}, "return_url": {"type": "string"}, "error_on_requires_action": {"type": "boolean"}, "confirm": {"type": "boolean"}, "on_behalf_of": {"type": "string"}, "application_fee_amount": {"type": "integer"}, "review_note": {"type": "string"}, "transfer_data": {"type": "object", "properties": {"destination": {"type": "string"}}}}}}}}}},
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

// stripeShop is a stand-in for Stripe's API at v's address, with the person's key and the calls above.
func stripeShop(t *testing.T) (*env, *restVendor) {
	e := newEnv(t)
	v := newRESTVendor(t)
	v.desc = shopDesc
	e.s.stripeAPIAt = v.URL
	e.enrol()
	return e, v
}

// deposit is a payment asked for as its row takes it, with what a case changes.
func deposit(change func(m map[string]any)) []map[string]any {
	m := map[string]any{"tool": "PostPaymentIntents", "name": "take_deposit", "title": "Take a payment",
		"amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2,
		"fixed_arguments": map[string]any{"currency": "eur"},
		"arguments": map[string]any{"amount": map[string]any{"path": "amount", "type": "integer", "required": true},
			"payment_method": map[string]any{"path": "payment_method", "type": "string"}}}
	if change != nil {
		change(m)
	}
	return []map[string]any{m}
}

// A person gives their own Stripe key to have deposits taken: the payment is in KIFF the minute the key is in. planque
// left it off its own list, since its fields' names end as a request's do, and the connection ended with "no tool named
// take_deposit; it lists:" and nothing after.
func TestAPaymentOnThePersonsOwnKeyIsConnected(t *testing.T) {
	e, v := stripeShop(t)
	st, out := e.askAPIGrant(v, deposit(nil), nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	if st, out := e.giveKey(out["id"].(string), out["digest"].(string), v.key); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("key: %d %v", st, out)
	}
	if _, ok := e.kiff.Connection(tenant, "take_deposit"); !ok {
		t.Error("take_deposit isn't in KIFF")
	}
}

// Every way a payment could pay somebody else, or not be counted, is refused when it's asked for, saying what to change,
// before anybody gives a key.
func TestAPaymentIsServedOnlyAsItsRowTakesIt(t *testing.T) {
	arg := func(name, kind string) func(map[string]any) {
		return func(m map[string]any) {
			m["arguments"].(map[string]any)["x"] = map[string]any{"path": name, "type": kind}
		}
	}
	fix := func(name string, value any) func(map[string]any) {
		return func(m map[string]any) { m["fixed_arguments"].(map[string]any)[name] = value }
	}
	for name, c := range map[string]struct {
		change func(map[string]any)
		says   string // "" is served
	}{
		"as it is":                     {nil, ""},
		"confirmed at once, as signed": {fix("confirm", true), ""},
		"not narrowed":                 {func(m map[string]any) { delete(m, "fixed_arguments"); delete(m, "arguments") }, "served narrowed"},
		"no amount named": {func(m map[string]any) {
			delete(m, "amount_argument")
			delete(m, "amount_unit")
			delete(m, "amount_scale")
		}, "amount_argument"},
		"counted in another currency": {fix("currency", "jpy"), "amount_unit"},
		"the currency left to the taf": {func(m map[string]any) {
			m["fixed_arguments"] = map[string]any{"confirm": false}
			arg("currency", "string")(m)
		}, "never leave them to the taf: currency"},
		"confirming left to the taf":       {arg("confirm", "boolean"), "never leave them to the taf: confirm"},
		"to another account, by the taf":   {arg("transfer_data.destination", "string"), "leave out transfer_data"},
		"to another account, fixed":        {fix("transfer_data.destination", "acct_2"), "leave out transfer_data"},
		"on somebody's behalf":             {arg("on_behalf_of", "string"), "leave out on_behalf_of"},
		"a fee to somebody":                {fix("application_fee_amount", 100), "leave out application_fee_amount"},
		"where the browser goes after":     {arg("return_url", "string"), "leave out return_url"},
		"a field Stripe adds, not on ours": {arg("review_note", "string"), "leave out review_note"},
	} {
		t.Run(name, func(t *testing.T) {
			e, v := stripeShop(t)
			st, out := e.askAPIGrant(v, deposit(c.change), nil)
			if said := mustJSONString(out); c.says == "" && st != 201 || c.says != "" && (st != 400 || !strings.Contains(said, c.says)) {
				t.Fatalf("%d %s", st, said)
			}
		})
	}
}

// Only the payment has a row: the others whose names read as a request's stay held, and it's said when they're asked for,
// never after the person gave their key. So does the payment's own shape anywhere but at Stripe's address.
func TestWhatHasNoRowIsRefusedBeforeTheKey(t *testing.T) {
	for _, op := range []string{"PostProxy", "PostInvoices", "PostCheckoutSessions", "PostPaymentLinks"} {
		e, v := stripeShop(t)
		if st, out := e.askAPIGrant(v, []map[string]any{{"tool": op, "name": "do_it", "title": "Do it"}}, nil); st != 400 || !strings.Contains(mustJSONString(out), "picks the operation it calls") {
			t.Errorf("%s: %d %v", op, st, out)
		}
	}
	e, v := stripeShop(t)
	e.s.stripeAPIAt = ""
	if st, out := e.askAPIGrant(v, deposit(nil), nil); st != 400 || !strings.Contains(mustJSONString(out), "picks the operation it calls") {
		t.Errorf("at another address: %d %v", st, out)
	}
}
