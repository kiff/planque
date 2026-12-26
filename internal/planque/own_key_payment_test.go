package planque

import (
	"encoding/json"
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
  "/invoices/{invoice}/finalize": {"post": {"operationId": "PostInvoicesInvoiceFinalize", "summary": "Finalise an invoice", "parameters": [{"name": "invoice", "in": "path", "required": true, "schema": {"type": "string"}}], "requestBody": {"content": {"application/json": {"schema": {"type": "object", "properties": {
   "auto_advance": {"type": "boolean"}}}}}}}},
  "/invoices/{invoice}": {"post": {"operationId": "PostInvoicesInvoice", "summary": "Change an invoice", "parameters": [{"name": "invoice", "in": "path", "required": true, "schema": {"type": "string"}}], "requestBody": {"content": {"application/json": {"schema": {"type": "object", "properties": {
   "auto_advance": {"type": "boolean"}, "description": {"type": "string"}}}}}}}},
  "/invoices": {"post": {"operationId": "PostInvoices", "summary": "Make an invoice", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
   "customer": {"type": "string"}, "auto_advance": {"type": "boolean"}, "collection_method": {"type": "string"}, "from_invoice": {"type": "object", "properties": {"action": {"type": "string"}, "invoice": {"type": "string"}}}}}}}}}},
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
	held := actHolds
	t.Cleanup(func() { actHolds = held })
	actHolds = slices.Clone(held)
	for _, h := range held {
		h.address = strings.Replace(h.address, "api.stripe.com", strings.TrimPrefix(v.URL, "http://"), 1)
		actHolds = append(actHolds, h)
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

// Only the payment has a row: the others whose fields could make another request stay held whole, and it's said when they're
// asked for, with what to leave out, never after the person gave their key. So does the payment's own shape anywhere but at
// Stripe's address.
func TestWhatHasNoRowIsRefusedBeforeTheKey(t *testing.T) {
	for op, leaves := range map[string]string{"PostProxy": "leave out request.httpMethod, request.url", "PostInvoices": "only with auto_advance fixed to false",
		"PostCheckoutSessions": "leave out cancel_url", "PostPaymentLinks": "leave out after_completion.redirect.url"} {
		e, v := stripeShop(t)
		if st, out := e.askAPIGrant(v, []map[string]any{{"tool": op, "name": "do_it", "title": "Do it"}}, nil); st != 400 || !strings.Contains(mustJSONString(out), leaves) {
			t.Errorf("%s: %d %v", op, st, out)
		}
	}
	e, v := stripeShop(t)
	describedRows = nil
	if st, out := e.askAPIGrant(v, deposit(nil), nil); st != 201 {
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

// Somebody has an invoice made from what they say: Stripe's operation for it has a field that would make it from another one, and
// a taf that isn't given that field can't use it. Given the field, or anything it's in, it stays held; so does a call sent on to
// an address that the taf gives.
func TestAnOperationIsHeldForTheFieldsItsTafIsGiven(t *testing.T) {
	arg := func(path, typ string) map[string]any { return map[string]any{"path": path, "type": typ} }
	for name, c := range map[string]struct {
		op          string
		args, fixed map[string]any
		says        string
	}{
		"an invoice, from its customer":                 {op: "PostInvoices", args: map[string]any{"customer": arg("customer", "string")}, fixed: map[string]any{"collection_method": "send_invoice", "auto_advance": false}},
		"and the invoice it's made from":                {op: "PostInvoices", args: map[string]any{"customer": arg("customer", "string"), "from": arg("from_invoice.invoice", "string")}, fixed: map[string]any{"auto_advance": false}},
		"with the action left to the taf":               {op: "PostInvoices", args: map[string]any{"customer": arg("customer", "string"), "do": arg("from_invoice.action", "string")}, fixed: map[string]any{"auto_advance": false}, says: "leave out from_invoice.action"},
		"with all that the action is in":                {op: "PostInvoices", args: map[string]any{"from": arg("from_invoice", "object")}, fixed: map[string]any{"auto_advance": false}, says: "leave out from_invoice.action"},
		"with the action fixed, for its person to read": {op: "PostInvoices", args: map[string]any{"from": arg("from_invoice.invoice", "string")}, fixed: map[string]any{"from_invoice.action": "revision", "auto_advance": false}},
		"a request sent on, by the taf":                 {op: "PostProxy", args: map[string]any{"url": arg("request.url", "string"), "how": arg("request.httpMethod", "string")}, says: "leave out request.httpMethod, request.url"},
		"a request sent on, to where it says":           {op: "PostProxy", args: map[string]any{"url": arg("request.url", "string"), "body": arg("request.body", "string")}},
	} {
		t.Run(name, func(t *testing.T) {
			e, v := stripeShop(t)
			tl := map[string]any{"tool": c.op, "name": "do_it", "title": "Do it", "arguments": c.args}
			if c.fixed != nil {
				tl["fixed_arguments"] = c.fixed
			}
			st, out := e.askAPIGrant(v, []map[string]any{tl}, nil)
			if said := mustJSONString(out); c.says == "" && st != 201 || c.says != "" && (st != 400 || !strings.Contains(said, c.says)) {
				t.Fatalf("%d %.600s", st, said)
			}
		})
	}
}

// A draft is only a draft, and finalising it only makes it a bill, on a person's own key as on a sign-in: Stripe goes on by itself
// where auto_advance is on. So each is granted with it held off, wherever the call's address is filled in; a change of an invoice
// may leave it as it was, and never set it.
func TestAnInvoiceNeverGoesOnByItself(t *testing.T) {
	collect := Argument{Type: "boolean", Path: "auto_advance"}
	for op, id := range map[string]bool{"PostInvoices": false, "PostInvoicesInvoice": true, "PostInvoicesInvoiceFinalize": true} {
		for name, c := range map[string]struct {
			taf   map[string]Argument
			fixed string
			ok    bool
		}{
			"held off":            {nil, "false", true},
			"left out":            {nil, "", op == "PostInvoicesInvoice"},
			"held on":             {nil, "true", false},
			"held as text":        {nil, `"false"`, false},
			"left to the taf":     {map[string]Argument{"collect": collect}, "", false},
			"off, and to the taf": {map[string]Argument{"collect": collect}, "false", false},
		} {
			t.Run(op+", on a key, "+name, func(t *testing.T) {
				e, v := stripeShop(t)
				args, fixed := map[string]any{}, map[string]any{}
				if id {
					args["invoice"] = map[string]any{"path": "invoice", "type": "string", "required": true}
				} else {
					args["customer"] = map[string]any{"path": "customer", "type": "string", "required": true}
				}
				for n, a := range c.taf {
					args[n] = map[string]any{"path": a.Path, "type": a.Type}
				}
				if c.fixed != "" {
					fixed["auto_advance"] = json.RawMessage(c.fixed)
				}
				st, out := e.askAPIGrant(v, []map[string]any{{"tool": op, "name": "do_it", "title": "Do it", "arguments": args, "fixed_arguments": fixed}}, nil)
				if said := mustJSONString(out); c.ok && st != 201 || !c.ok && st != 400 || !c.ok && c.fixed != "false" && !strings.Contains(said, "only with auto_advance fixed to false") {
					t.Fatalf("%d %.600s", st, said)
				}
			})
			t.Run(op+", on a sign-in, "+name, func(t *testing.T) {
				pinned, _ := json.Marshal(op)
				tl := ToolRequest{Tool: stripeWrite, Name: "do_ab12", Title: "Do it", Arguments: map[string]Argument{"what": {Type: "string", Path: "parameters.what"}},
					Fixed: map[string]json.RawMessage{stripeOperation: pinned}}
				for n, a := range c.taf {
					tl.Arguments[n] = Argument{Type: a.Type, Path: "parameters." + a.Path}
				}
				if c.fixed != "" {
					tl.Fixed["parameters.auto_advance"] = json.RawMessage(c.fixed)
				}
				if r := checkNarrowing(tl); (r == nil) != c.ok {
					t.Fatalf("%+v", r)
				}
			})
		}
	}
	for path, held := range map[string]string{"/v1/invoices/{invoice}/finalize": "PostInvoicesInvoiceFinalize", "/v1/invoices/in_1/finalize": "PostInvoicesInvoiceFinalize",
		"/v1/invoices/{a}/{b}": "PostInvoicesInvoiceFinalize", "/{all}": "PostInvoices", "/V1/Invoices/{invoice}/finali%7Ae/": "PostInvoicesInvoiceFinalize",
		"/v1/invoices": "PostInvoices", "/v1/{things}": "PostInvoices", "/v1/invoices/{invoice}": "PostInvoicesInvoice",
		"/v1/invoices/{invoice}/void": "PostInvoicesInvoice", "/v1/customers": "", "/v1/invoiceitems": ""} {
		at, _, _ := addressOf("https://api.stripe.com", CatalogTool{Path: path})
		if h, _ := heldAct(at, "post"); h.operation != held {
			t.Errorf("%s: %q, want %q", path, h.operation, held)
		}
	}
	if h, ok := heldAct("api.stripe.com/v1/invoices", "GET"); ok {
		t.Errorf("a look is held: %+v", h)
	}
}

// A field that the grant doesn't give is never sent: a call that carries it is refused, and nothing leaves.
func TestAFieldOutsideTheGrantIsNeverSent(t *testing.T) {
	tl := ToolRequest{Tool: "PostInvoices", Name: "make_draft", Arguments: map[string]Argument{"customer": {Type: "string", Path: "customer"}},
		Fixed: map[string]json.RawMessage{"auto_advance": json.RawMessage(`false`)}}
	if b, err := tl.vendorArgs(map[string]any{"customer": "cus_1"}); err != nil || string(b) != `{"auto_advance":false,"customer":"cus_1"}` {
		t.Fatalf("%s %v", b, err)
	}
	for name, v := range map[string]any{"auto_advance": true, "from_invoice": map[string]any{"action": "revision"}, "from_invoice.action": "revision", "metadata": map[string]any{}} {
		if b, err := tl.vendorArgs(map[string]any{"customer": "cus_1", name: v}); err == nil {
			t.Errorf("%s was sent on: %s", name, b)
		}
	}
}
