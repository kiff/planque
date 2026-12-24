package planque

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/rest"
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
   "amount": {"type": "integer"}, "currency": {"type": "string"}, "payment_method": {"type": "string"}, "description": {"type": "string"}, "capture_method": {"type": "string"}, "return_url": {"type": "string"}, "error_on_requires_action": {"type": "boolean"}, "confirm": {"type": "boolean"}, "on_behalf_of": {"type": "string"}, "receipt_email": {"type": "string"}, "application_fee_amount": {"type": "integer"}, "review_note": {"type": "string"}, "transfer_data": {"type": "object", "properties": {"destination": {"type": "string"}}}}}}}}}},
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
	// The reviewed rows, at the stand-in's address too.
	was := describedRows
	t.Cleanup(func() { describedRows = was })
	describedRows = slices.Clone(was)
	for _, r := range was {
		r.address = strings.Replace(r.address, "api.stripe.com", strings.TrimPrefix(v.URL, "http://"), 1)
		describedRows = append(describedRows, r)
	}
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

// Invariant: what KIFF is told a payment is rests on the call planque reviewed, and on no name
// Category: correctness
// Attack: a person who writes German, Japanese or Arabic has their payment named in their words, or in words that say nothing
// Refused: it goes to KIFF by the name its tables have it under, as money, and keeps it at an update
func TestAPaymentIsKnownToKIFFByTheVendorsName(t *testing.T) {
	for _, name := range []string{"take_deposit", "anzahlung_einziehen", "tetsukekin_uketori", "akhdh_arbun", "do_it"} {
		e, v := stripeShop(t)
		_, out := e.askAPIGrant(v, deposit(func(m map[string]any) { m["name"] = name }), nil)
		id := out["id"].(string)
		if st, out := e.giveKey(id, out["digest"].(string), v.key); st != 200 {
			t.Fatalf("%s: %d %v", name, st, out)
		}
		g, err := e.s.loadGrant(context.Background(), tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		e.s.refreshRegistration(context.Background(), g)
		if c, _ := e.kiff.Connection(tenant, name); c.App != "" || c.VendorTool != "STRIPE_CREATE_PAYMENT_INTENT" || e.kiff.Patched != 1 {
			t.Errorf("%s: KIFF has it as %q %q, updated %d times", name, c.App, c.VendorTool, e.kiff.Patched)
		}
	}
}

// Another call on the same key, and the payment's shape anywhere but at Stripe's address, go by the name they were given:
// planque reviewed neither.
func TestOnlyAReviewedCallGoesByTheVendorsName(t *testing.T) {
	const at = "https://api.stripe.com/v1"
	pay := GrantedTool{ToolRequest: ToolRequest{Tool: "PostPaymentIntents", AmountArg: "amount", AmountUnit: "EUR",
		Fixed: map[string]json.RawMessage{"currency": json.RawMessage(`"eur"`)}, Arguments: map[string]Argument{"amount": {Path: "amount", Type: "integer"}}},
		Method: "POST", Path: "/payment_intents"}
	changed := func(change func(*GrantedTool)) GrantedTool {
		c := pay
		change(&c)
		return c
	}
	for name, c := range map[string]struct {
		base string
		tool GrantedTool
		ok   bool
	}{
		"the payment":             {at, pay, true},
		"at another address":      {"https://api.stripe.example/v1", pay, false},
		"another call":            {at, changed(func(t *GrantedTool) { t.Path = "/invoices" }), false},
		"a look at the same one":  {at, changed(func(t *GrantedTool) { t.Method = "GET" }), false},
		"with no amount counted":  {at, changed(func(t *GrantedTool) { t.AmountArg = "" }), false},
		"one that's never served": {at, changed(func(t *GrantedTool) { t.Path = "/forwarding/requests" }), false},
	} {
		g := &Grant{Request: Request{API: &APIRequest{Base: c.base}}}
		if goes := reviewedCall(g, c.tool); (goes != "") != c.ok {
			t.Errorf("%s: goes by %q, want the vendor's name %v", name, goes, c.ok)
		}
	}
	// The name is one KIFF's tables have, as money: any other would leave the call to its words again.
	for _, r := range describedRows {
		if r.never != "" {
			continue
		}
		app, _, _ := strings.Cut(strings.ToLower(r.name), "_")
		b, err := os.ReadFile("../connector/kiffclasses/" + app + ".json")
		if err != nil || !regexp.MustCompile(`"name": "`+r.name+`",\s*"class": "money"`).Match(b) {
			t.Errorf("KIFF's tables have no money row for %q: %v", r.name, err)
		}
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
		"a receipt sent by the taf":    {arg("receipt_email", "string"), "never leave them to the taf: receipt_email"},
		"no currency fixed": {func(m map[string]any) {
			m["fixed_arguments"] = map[string]any{"confirm": false}
			arg("currency", "string")(m)
		}, "fix currency in fixed_arguments"},
		"no amount named": {func(m map[string]any) {
			delete(m, "amount_argument")
			delete(m, "amount_unit")
			delete(m, "amount_scale")
		}, "name the argument at amount in amount_argument"},
		"counted in another currency": {fix("currency", "jpy"), "amount_unit"},
		"the currency left to the taf": {func(m map[string]any) {
			m["fixed_arguments"] = map[string]any{"confirm": false}
			arg("currency", "string")(m)
		}, "never leave it to the taf"},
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
	describedRows = nil
	if st, out := e.askAPIGrant(v, deposit(nil), nil); st != 400 || !strings.Contains(mustJSONString(out), "picks the operation it calls") {
		t.Errorf("at another address: %d %v", st, out)
	}
}

// However its address is written, a call that could go to a reviewed one is judged by its row, and one that can't isn't.
func TestAReviewedCallIsFoundByWhereItGoes(t *testing.T) {
	const pay, forward = "api.stripe.com/v1/payment_intents", "api.stripe.com/v1/forwarding/requests"
	for name, c := range map[string]struct {
		base, path, row string
		whole           bool
	}{
		"as Stripe writes it":              {"https://api.stripe.com/", "/v1/payment_intents", pay, true},
		"its version in the base":          {"https://api.stripe.com/v1", "/payment_intents", pay, true},
		"in capitals":                      {"HTTPS://API.Stripe.COM", "/v1/Payment_Intents", pay, true},
		"with its port and a dot":          {"https://api.stripe.com.:443", "/v1/payment_intents", pay, true},
		"with slashes and steps":           {"https://api.stripe.com//v1/", "/x/..//./payment_intents/", pay, true},
		"escaped":                          {"https://api.stripe.com", "/v1/payment%5Fintents", pay, true},
		"escaped in the base":              {"https://api.stripe.com/v%31", "/payment_intents", pay, true},
		"filled in by each call":           {"https://api.stripe.com/v1", "/{p}", pay, false},
		"half filled in":                   {"https://api.stripe.com", "/v1/payment_{kind}", pay, false},
		"all of it filled in":              {"https://api.stripe.com", "/{p}", pay, false},
		"in two parts":                     {"https://api.stripe.com", "/{version}/{thing}", pay, false},
		"a query in the base":              {"https://api.stripe.com/v1?on_behalf_of=acct_2", "/payment_intents", pay, false},
		"a query in the path":              {"https://api.stripe.com/v1", "/payment_intents?on_behalf_of=acct_2", pay, false},
		"the forwarding request":           {"https://api.stripe.com/v1", "/forwarding/requests", forward, true},
		"the forwarding request, by parts": {"https://api.stripe.com/v1", "/forwarding/{what}", forward, false},
		"a coupon":                         {"https://api.stripe.com/v1", "/coupons", "", false},
		"one payment, changed":             {"https://api.stripe.com/v1", "/payment_intents/{intent}", "", false},
		"a customer":                       {"https://api.stripe.com/v1", "/customers/{customer}", "", false},
		"another host":                     {"https://api.stripe.com.example.com/v1", "/payment_intents", "", false},
		"another port":                     {"https://api.stripe.com:8443/v1", "/payment_intents", "", false},
	} {
		row, whole, found := describedRowOf(c.base, CatalogTool{Method: "post", Path: c.path})
		if found != (c.row != "") || row.address != c.row || whole != c.whole {
			t.Errorf("%s: %q whole %v, want %q whole %v", name, row.address, whole, c.row, c.whole)
		}
	}
	if row, whole, _ := describedRowOf("https://api.stripe.com:0443/v1", CatalogTool{Method: "POST", Path: "/payment_intents"}); row.address != pay || !whole {
		t.Error("a port with a zero before it passes beside the row")
	}
	// The client that calls reads these as Stripe's host, so an address written so is asked for again, in plain letters.
	for name, base := range map[string]string{"a wide a": "https://\uff41pi.stripe.com/v1", "an ideographic full stop": "https://api\u3002stripe.com/v1",
		"a long s": "https://api.\u017ftripe.com/v1", "a soft hyphen": "https://api.str\u00adipe.com/v1", "escaped": "https://%EF%BD%81pi.stripe.com/v1"} {
		if (&rest.Client{}).CheckURL(base) == nil {
			t.Errorf("%s: planque would call it", name)
		}
	}
	if err := (&rest.Client{}).CheckURL("https://xn--bcher-kva.example/v1"); err != nil {
		t.Errorf("a host in another alphabet, by its own name: %v", err)
	}
	if _, _, found := describedRowOf("https://api.stripe.com/v1", CatalogTool{Method: "GET", Path: "/payment_intents"}); found {
		t.Error("a list of payments is judged as a payment")
	}
	// Written in parts, a payment is refused whatever else it does right; the forwarding request always is.
	s := &Server{}
	for name, c := range map[string]struct{ path, says string }{"a payment": {"/{p}", "with no parameter in it"}, "the forwarding request": {"/forwarding/requests", "to an address the call names"}} {
		op := CatalogTool{Method: "POST", Path: c.path, InputSchema: []byte(`{"type":"object","properties":{"amount":{"type":"integer"}}}`)}
		if why := s.moneyFloor(tenant, "https://api.stripe.com/v1", ToolRequest{Tool: "x"}, op, true); !strings.Contains(why, c.says) {
			t.Errorf("%s: %q", name, why)
		}
	}
}
