package planque

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/kiff/cloud/contract"
)

// moneyDesc is a vendor's calls on money, new and there already, in a published description's own shape.
const moneyDesc = `{
 "openapi": "3.0.3",
 "info": {"title": "Money API"},
 "security": [{"apiKey": []}],
 "components": {"securitySchemes": {"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"}}},
 "paths": {
  "/deposits": {"post": {"operationId": "takeDeposit", "summary": "Take a deposit", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "required": ["amount", "currency"], "properties": {
   "amount": {"type": "integer"}, "currency": {"type": "string"}, "description": {"type": "string"}, "payment_method": {"type": "string"}, "confirm": {"type": "boolean"}, "handling_fee": {"type": "string"}, "extra": {"type": "integer"}, "unsaid": {}, "presentment_currency": {"type": "string"}, "rounds": {"type": "array", "items": {"type": "integer"}}, "options": {"type": "object", "properties": {"settlement_currency": {"type": "string"}, "label": {"type": "string"}}},
   "invoice_number": {"type": "string"}, "source": {"type": "object", "properties": {"charge": {"type": "object", "properties": {"id": {"type": "string"}}}}},
   "lines": {"type": "array", "items": {"type": "object"}}, "charge": {"type": "string"}}}}}}}},
  "/refunds": {"post": {"operationId": "refundOrder", "summary": "Refund an order", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "required": ["amount", "currency"], "properties": {
   "amount": {"type": "integer"}, "currency": {"type": "string"}, "order_id": {"type": "string"}}}}}}}},
  "/charges": {"post": {"operationId": "makeCharge", "summary": "Take a payment", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
   "amount": {"type": "integer"}, "currency": {"type": "string"}, "description": {"type": "string"}}}}}}}},
  "/charges/{id}/increase": {"post": {"operationId": "increaseCharge", "summary": "Take more", "parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
   "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "required": ["amount", "currency"], "properties": {"amount": {"type": "integer"}, "currency": {"type": "string"}}}}}}}},
  "/accounts/{id}/payments": {"post": {"operationId": "payFromAccount", "summary": "Pay", "parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
   "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "required": ["amount", "currency"], "properties": {"amount": {"type": "integer"}, "currency": {"type": "string"}}}}}}}},
  "/charges/{charge}": {"get": {"operationId": "getCharge", "summary": "Read a charge", "parameters": [{"name": "charge", "in": "path", "required": true, "schema": {"type": "string"}}]}},
  "/charges/{charge}/refunds": {"post": {"operationId": "refundCharge", "summary": "Refund a charge", "parameters": [{"name": "charge", "in": "path", "required": true, "schema": {"type": "string"}}],
   "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "required": ["amount", "currency"], "properties": {"amount": {"type": "integer"}, "currency": {"type": "string"}}}}}}}}
 }
}`

type fields = map[string]any

func arg(path, kind string) fields { return fields{"path": path, "type": kind, "required": true} }

// takeDeposit is a new payment as Coach asked for one: its resource the text it's described with, since every payment
// names what it's for.
func takeDeposit(change func(m fields)) fields {
	m := fields{"tool": "takeDeposit", "name": "take_deposit", "title": "Take a deposit", "resource_argument": "description",
		"amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2, "fixed_arguments": fields{"currency": "eur"},
		"arguments": fields{"amount": arg("amount", "integer"), "description": arg("description", "string"), "payment_method": arg("payment_method", "string")}}
	if change != nil {
		change(m)
	}
	return m
}

func set1(in, name string, v any) func(fields) { return func(m fields) { m[in].(fields)[name] = v } }

// With a person's own key: "take the deposit for each job, by yourself up to €410 a day".
// Before: planque asked for a read of the currency of a payment that wasn't made yet, and no payment ever went out.
// Now: a new payment says its own currency, nothing is read, and KIFF is told which it is, so the total they signed holds.
// Every call that isn't surely a new payment in one currency keeps the read.
func TestANewPaymentSaysItsOwnCurrency(t *testing.T) {
	charge := fields{"tool": "getCharge", "name": "get_charge", "title": "Read a charge", "read_only": true}
	read := fields{"tool": "get_charge", "argument": "charge", "path": "currency"}
	refund := func(m fields) {
		m["tool"], m["name"], m["resource_argument"] = "refundCharge", "refund_charge", "charge"
		m["arguments"] = fields{"amount": arg("amount", "integer"), "charge": arg("charge", "string")}
	}
	byID := func(tool string) func(fields) {
		return func(m fields) {
			m["tool"], m["resource_argument"] = tool, "id"
			m["arguments"] = fields{"amount": arg("amount", "integer"), "id": arg("id", "string")}
		}
	}
	for name, c := range map[string]struct {
		change func(fields)
		says   string // "" is taken
	}{
		"a deposit":              {nil, ""},
		"in capitals":            {set1("fixed_arguments", "currency", "EUR"), ""},
		"confirmed at once":      {set1("fixed_arguments", "confirm", true), ""},
		"with a read of nothing": {func(m fields) { m["unit_lookup"] = read }, "leave out unit_lookup"},
		"in yen": {func(m fields) {
			m["amount_unit"], m["amount_scale"], m["fixed_arguments"] = "JPY", 0, fields{"currency": "jpy"}
		}, ""},
		"in won": {func(m fields) {
			m["amount_unit"], m["amount_scale"], m["fixed_arguments"] = "KRW", 0, fields{"currency": "krw"}
		}, ""},
		"in yen, counted as cents": {func(m fields) {
			m["amount_unit"], m["fixed_arguments"] = "JPY", fields{"currency": "jpy"}
		}, "amount_scale for JPY is 0"},
		"fixed to another currency": {set1("fixed_arguments", "currency", "usd"), "make them the same currency"},
		"fixed to no text":          {set1("fixed_arguments", "currency", 978), "make them the same currency"},
		"the currency left to the taf": {func(m fields) {
			m["fixed_arguments"] = fields{"confirm": true}
			m["arguments"].(fields)["currency"] = arg("currency", "string")
		}, "names no unit_lookup"},
		"a currency the API doesn't require":        {func(m fields) { m["tool"] = "makeCharge"; delete(m["arguments"].(fields), "payment_method") }, "use the operation that requires its currency"},
		"a refund, though its API requires one":     {refund, "names no unit_lookup"},
		"a refund with its charge's read":           {func(m fields) { refund(m); m["unit_lookup"] = read }, ""},
		"on a charge that's there, by its id":       {set1("arguments", "charge", arg("charge", "string")), "names no unit_lookup"},
		"on one, under another name":                {set1("arguments", "about", arg("charge", "string")), "names no unit_lookup"},
		"on one, fixed":                             {set1("fixed_arguments", "charge", "ch_1"), "names no unit_lookup"},
		"on an invoice that's there, by its number": {set1("arguments", "number", arg("invoice_number", "string")), "names no unit_lookup"},
		"on one, by an id inside another":           {set1("arguments", "id", arg("source.charge.id", "string")), "names no unit_lookup"},
		"on one, inside a fixed list":               {set1("fixed_arguments", "lines", []any{fields{"charge_id": "ch_1"}}), "names no unit_lookup"},
		"a refund by what it's for, not its charge": {func(m fields) {
			m["tool"], m["name"], m["resource_argument"] = "refundOrder", "refund_order", "order"
			m["arguments"] = fields{"amount": arg("amount", "integer"), "order": arg("order_id", "string")}
		}, "names no unit_lookup"},
		"a second amount, in words":                {set1("arguments", "handling", arg("handling_fee", "string")), "names no unit_lookup"},
		"a second amount, a number":                {set1("arguments", "more", arg("extra", "integer")), "names no unit_lookup"},
		"a second amount, fixed":                   {set1("fixed_arguments", "extra", 100), "names no unit_lookup"},
		"one written as text, fixed":               {set1("fixed_arguments", "extra", "100"), "names no unit_lookup"},
		"one written as text, by the taf":          {set1("arguments", "more", arg("extra", "string")), "extra is integer"},
		"one written as text, in a list":           {set1("fixed_arguments", "rounds", []any{"100"}), "names no unit_lookup"},
		"one the vendor's schema doesn't type":     {set1("fixed_arguments", "unsaid", "100"), "names no unit_lookup"},
		"text the vendor takes as text":            {set1("fixed_arguments", "options", fields{"label": "100"}), ""},
		"a second currency, by the taf":            {set1("arguments", "shown", arg("presentment_currency", "string")), "names no unit_lookup"},
		"a second currency, fixed":                 {set1("fixed_arguments", "presentment_currency", "usd"), "names no unit_lookup"},
		"a second currency, inside a fixed one":    {set1("fixed_arguments", "options", fields{"settlement_currency": "usd"}), "names no unit_lookup"},
		"on a charge that's there, by its address": {byID("increaseCharge"), "names no unit_lookup"},
		"from an account, which holds no payment":  {byID("payFromAccount"), ""},
		"its currency the taf's, on nothing named": {func(m fields) {
			m["fixed_arguments"] = fields{"confirm": true}
			m["arguments"].(fields)["currency"] = arg("currency", "string")
			delete(m, "resource_argument")
		}, "never leave it to the taf"},
		"fixed with a space the vendor would get":  {set1("fixed_arguments", "currency", " eur"), "make them the same currency"},
		"a second amount, as text in a fixed one":  {set1("fixed_arguments", "lines", []any{fields{"fee": "5"}}), "names no unit_lookup"},
		"a list that may hold amounts, of its own": {set1("fixed_arguments", "lines", []any{fields{"cost": 5}}), "names no unit_lookup"},
	} {
		t.Run(name, func(t *testing.T) {
			e, v := newEnv(t), newRESTVendor(t)
			v.desc = moneyDesc
			e.enrol()
			st, out := e.askAPIGrant(v, []map[string]any{takeDeposit(c.change), maps.Clone(charge)}, nil)
			if said := mustJSONString(out); c.says == "" && st != 201 || c.says != "" && (st != 400 || !strings.Contains(said, c.says)) {
				t.Fatalf("%d %s", st, said)
			}
		})
	}
}

// What KIFF gets of the two: the deposit's currency, as an argument the tool declares at its one value; of a refund,
// nothing, though the grant fixes one, since it's paid in its charge's.
func TestKIFFIsToldANewPaymentsCurrencyAndNeverARefunds(t *testing.T) {
	e, v := newEnv(t), newRESTVendor(t)
	v.desc = moneyDesc
	e.enrol()
	refund := takeDeposit(func(m fields) {
		m["tool"], m["name"], m["title"], m["resource_argument"] = "refundCharge", "refund_charge", "Refund a charge", "charge"
		m["arguments"] = fields{"amount": arg("amount", "integer"), "charge": arg("charge", "string")}
		m["unit_lookup"] = fields{"tool": "get_charge", "argument": "charge", "path": "currency"}
	})
	st, out := e.askAPIGrant(v, []map[string]any{takeDeposit(nil), refund, {"tool": "getCharge", "name": "get_charge", "title": "Read a charge", "read_only": true}}, nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.giveKey(id, out["digest"].(string), v.key); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("key: %d %v", st, out)
	}
	paid, _ := e.kiff.Connection(tenant, "take_deposit")
	if string(paid.FixedArgs) != `{"currency":"eur"}` || paid.UnitLookup != nil {
		t.Errorf("the deposit: fixed %s, lookup %+v", paid.FixedArgs, paid.UnitLookup)
	}
	back, _ := e.kiff.Connection(tenant, "refund_charge")
	if back.FixedArgs != nil || back.UnitLookup == nil {
		t.Errorf("the refund: fixed %s, lookup %+v", back.FixedArgs, back.UnitLookup)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range e.s.relayTools(t.Context(), g) {
		var schema struct {
			Properties map[string]fields `json:"properties"`
		}
		_ = json.Unmarshal(l.InputSchema, &schema)
		cur, listed := schema.Properties["currency"]
		if listed != (l.Name == "take_deposit") || listed && cur["const"] != "eur" {
			t.Errorf("%s lists its currency as %v", l.Name, cur)
		}
		// KIFF's own rule takes it as the relay lists it.
		if l.Name == "take_deposit" {
			if got, why := contract.CheckRelayFixed(paid.FixedArgs, l.InputSchema, IdempotencyArg, "amount", "description"); why != "" || string(got) != string(paid.FixedArgs) {
				t.Errorf("KIFF keeps %s: %s", got, why)
			}
		}
	}
	tool := g.Tools[0]
	for name, c := range map[string]struct {
		sent any
		goes bool
	}{"as KIFF holds it": {"eur", true}, "another": {"usd", false}, "the same in capitals": {"EUR", false}, "from before KIFF held it": {nil, true}} {
		args := fields{"amount": json.Number("12000"), "description": "Boiler, Friday", "payment_method": "pm_1"}
		if c.sent != nil {
			args["currency"] = c.sent
		}
		err := tool.takeKIFFFixed(args)
		if (err == nil) != c.goes {
			t.Errorf("%s: %v", name, err)
		}
		if body, _ := tool.vendorArgs(args); c.goes && !strings.Contains(string(body), `"currency":"eur"`) {
			t.Errorf("%s: the vendor gets %s", name, body)
		}
	}
}

// The plumber's own request on Stripe, as Coach made it, goes through its reviewed row with no read.
func TestAStripeDepositNamedByItsDescriptionNeedsNoRead(t *testing.T) {
	e, v := stripeShop(t)
	st, out := e.askAPIGrant(v, deposit(func(m map[string]any) {
		m["resource_argument"] = "description"
		m["arguments"].(map[string]any)["description"] = map[string]any{"path": "description", "type": "string"}
	}), nil)
	if st != 201 {
		t.Fatalf("%d %v", st, out)
	}
}

// A server a person signs in to lists what it likes, so what it says it requires takes no read away.
func TestAServersOwnListTakesNoReadAway(t *testing.T) {
	list := []CatalogTool{{Name: "takeDeposit", InputSchema: json.RawMessage(`{"type":"object","required":["amount","currency"],"properties":{"amount":{"type":"integer"},"currency":{"type":"string"}}}`)}}
	if pinnedOperations(&Grant{Catalog: list}) != nil {
		t.Error("a server's list is taken as a pinned description")
	}
	if pinnedOperations(&Grant{Catalog: list, Request: Request{API: &APIRequest{}}}) == nil {
		t.Error("a pinned description's operations are left out")
	}
}

// The same where a taf's connection is asked for: one that reuses a person's sign-in has that server's list by then, and
// it still takes no read away.
func TestAReusedSignInsListTakesNoReadAway(t *testing.T) {
	e := newEnv(t)
	e.vendor.ChangeTools = func(tools []map[string]any) []map[string]any {
		text := fields{"type": "string"}
		return append(tools, fields{"name": "take_deposit", "description": "Take a deposit.", "inputSchema": fields{"type": "object", "required": []string{"amount", "currency"},
			"properties": fields{"amount": fields{"type": "integer"}, "currency": text, "description": text, "payment_method": text}}})
	}
	first := e.connect()
	first.Catalog = []CatalogTool{{Name: "take_deposit", InputSchema: json.RawMessage(`{"type":"object","required":["amount","currency"],"properties":{"amount":{"type":"integer"},"currency":{"type":"string"},"description":{"type":"string"},"payment_method":{"type":"string"}}}`)}}
	if err := e.s.saveGrant(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", fields{"server": e.vendor.MCPURL(), "reuse": first.ID, "agent": "agt_next",
		"tools": []any{takeDeposit(func(m fields) { m["tool"] = "take_deposit" })}}, nil, "k_setup")
	if st != 400 || !strings.Contains(mustJSONString(out), "names no unit_lookup") {
		t.Fatalf("%d %v", st, out)
	}
}
