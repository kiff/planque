package planque

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

// The money floor is default-deny on a route that isn't managed: a tool is
// served only by a reviewed row, matched on the tool and the operation it's
// fixed to, never by what its name says. Until KIFF marks an account as asking
// on every call of an unreviewed tool, every other tool is held, reads
// included; with the mark, on K4, it's served with no declared amount.
func TestTheMoneyFloorServesOnlyReviewedRows(t *testing.T) {
	const vendor = "https://mcp.vendor.example/mcp"
	off, asks := &Server{}, &Server{}
	op := func(v string) map[string]json.RawMessage {
		return map[string]json.RawMessage{stripeOperation: json.RawMessage(`"` + v + `"`)}
	}
	opSchema := json.RawMessage(`{"type":"object","properties":{"operation":{"type":"string"},"body":{"type":"object"}}}`)
	httpSchema := json.RawMessage(`{"type":"object","properties":{"method":{"type":"string"},"path":{"type":"string"}}}`)
	argSchema := func(name string) json.RawMessage {
		return json.RawMessage(`{"type":"object","properties":{"` + name + `":{"type":"string"}}}`)
	}
	nestedHTTP := json.RawMessage(`{"type":"object","properties":{"request":{"type":"object","properties":{"method":{"type":"string"},"path":{"type":"string"}}}}}`)
	stripeOpSchema := json.RawMessage(`{"type":"object","properties":{"stripe_api_operation_id":{"type":"string"},"params":{"type":"object"}}}`)
	fix := func(kv ...string) map[string]json.RawMessage {
		m := map[string]json.RawMessage{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = json.RawMessage(kv[i+1])
		}
		return m
	}
	const (
		unreviewed = "has no reviewed row"
		money      = "moves money, and on this account"
		broad      = "picks the operation it calls"
		noAmount   = "moves money with no declared amount"
		expands    = "lets Stripe expand linked objects"
		link       = "answers a link anyone can open"
	)
	withExpand := func(t ToolRequest, fixed map[string]json.RawMessage, args map[string]Argument) ToolRequest {
		t.Fixed = maps.Clone(t.Fixed)
		maps.Copy(t.Fixed, fixed)
		t.Arguments = args
		return t
	}
	invoices := ToolRequest{Tool: stripeRead, Fixed: op(stripeListInvoices)}
	for _, c := range []struct {
		name                  string
		server                string
		tool                  ToolRequest
		schema                json.RawMessage
		off, k4, asks, offAsk string // a part of why it's held, or "" when served
	}{
		// A vendor's server with no reviewed rows: the name never decides.
		{"a money tool with a plain name", vendor, ToolRequest{Tool: "settle_up", AmountArg: "amount"}, argSchema("amount"), unreviewed, unreviewed, "", unreviewed},
		{"a plain read", vendor, ToolRequest{Tool: "list_items", ReadOnly: true}, argSchema("query"), unreviewed, unreviewed, "", unreviewed},
		{"a refund, no amount", vendor, ToolRequest{Tool: "create_refund"}, argSchema("charge"), unreviewed, unreviewed, "", unreviewed},
		{"a tool that names its operation", vendor, ToolRequest{Tool: "run"}, opSchema, broad, broad, broad, broad},
		{"the same, its operation fixed", vendor, ToolRequest{Tool: "run", Fixed: map[string]json.RawMessage{"operation": json.RawMessage(`"list_items"`)}}, opSchema, unreviewed, unreviewed, "", unreviewed},
		{"a method and a path", vendor, ToolRequest{Tool: "http_request"}, httpSchema, broad, broad, broad, broad},
		// Both fixed narrows it; either one alone doesn't.
		{"a method and a path, the method fixed", vendor, ToolRequest{Tool: "http_request", Fixed: fix("method", `"GET"`)}, httpSchema, broad, broad, broad, broad},
		{"a method and a path, the path fixed", vendor, ToolRequest{Tool: "http_request", Fixed: fix("path", `"/v1/charges"`)}, httpSchema, broad, broad, broad, broad},
		{"a method and a path, both fixed", vendor, ToolRequest{Tool: "http_request", Fixed: fix("method", `"GET"`, "path", `"/v1/charges"`)}, httpSchema, unreviewed, unreviewed, "", unreviewed},
		{"a tool that names another tool", vendor, ToolRequest{Tool: "execute"}, argSchema("tool_slug"), broad, broad, broad, broad},
		{"a GraphQL mutation", vendor, ToolRequest{Tool: "graphql_write"}, argSchema("mutation"), broad, broad, broad, broad},
		// Every property is read, at any depth and in every branch; a name counts whole or by its last part.
		{"an operation by its last part", vendor, ToolRequest{Tool: "call"}, argSchema("vendor_operation_id"), broad, broad, broad, broad},
		{"a nested method and path", vendor, ToolRequest{Tool: "call"}, nestedHTTP, broad, broad, broad, broad},
		{"a nested method and path, the method fixed", vendor, ToolRequest{Tool: "call", Fixed: fix("request.method", `"GET"`)}, nestedHTTP, broad, broad, broad, broad},
		{"a nested method and path, both fixed", vendor, ToolRequest{Tool: "call", Fixed: fix("request.method", `"GET"`, "request.path", `"/v1/charges"`)}, nestedHTTP, unreviewed, unreviewed, "", unreviewed},
		{"a nested request fixed whole", vendor, ToolRequest{Tool: "call", Fixed: fix("request", `{"method":"GET","path":"/v1/charges"}`)}, nestedHTTP, unreviewed, unreviewed, "", unreviewed},
		{"an operation in a oneOf branch", vendor, ToolRequest{Tool: "call"}, json.RawMessage(`{"type":"object","oneOf":[{"properties":{"query":{"type":"string"}}},{"properties":{"action":{"type":"string"}}}]}`), broad, broad, broad, broad},
		{"an operation in a list's items", vendor, ToolRequest{Tool: "batch", Fixed: fix("steps.operation", `"list"`)}, json.RawMessage(`{"type":"object","properties":{"steps":{"type":"array","items":{"type":"object","properties":{"operation":{"type":"string"}}}}}}`), broad, broad, broad, broad},
		{"a schema that refers elsewhere", vendor, ToolRequest{Tool: "call"}, json.RawMessage(`{"type":"object","properties":{"input":{"$ref":"#/definitions/Input"}}}`), broad, broad, broad, broad},
		{"an operation under then", vendor, ToolRequest{Tool: "call", Fixed: fix("operation", `"list"`)}, json.RawMessage(`{"type":"object","if":{"properties":{"mode":{"const":"raw"}}},"then":{"properties":{"operation":{"type":"string"}}}}`), broad, broad, broad, broad},
		{"an operation under a dependent schema", vendor, ToolRequest{Tool: "call"}, json.RawMessage(`{"type":"object","properties":{"mode":{"type":"string"}},"dependentSchemas":{"mode":{"properties":{"action":{"type":"string"}}}}}`), broad, broad, broad, broad},
		{"property names a field depends on", vendor, ToolRequest{Tool: "call"}, json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"dependencies":{"query":["limit"]}}`), unreviewed, unreviewed, "", unreviewed},
		{"a method and a path in camelCase", vendor, ToolRequest{Tool: "call"}, json.RawMessage(`{"type":"object","properties":{"httpMethod":{"type":"string"},"apiPath":{"type":"string"}}}`), broad, broad, broad, broad},
		{"an operation under additionalItems", vendor, ToolRequest{Tool: "call"}, json.RawMessage(`{"type":"object","properties":{"steps":{"type":"array","additionalItems":{"properties":{"action":{"type":"string"}}}}}}`), broad, broad, broad, broad},
		{"words that only end in op or method", vendor, ToolRequest{Tool: "call"}, json.RawMessage(`{"type":"object","properties":{"shop":{"type":"string"},"top":{"type":"integer"},"transaction":{"type":"string"},"adverb":{"type":"string"},"desktop":{"type":"string"}}}`), unreviewed, unreviewed, "", unreviewed},
		{"a method and a path after capitals", vendor, ToolRequest{Tool: "call"}, json.RawMessage(`{"type":"object","properties":{"HTTPMethod":{"type":"string"},"requestURL":{"type":"string"}}}`), broad, broad, broad, broad},
		{"a dynamic reference", vendor, ToolRequest{Tool: "call"}, json.RawMessage(`{"type":"object","properties":{"input":{"$dynamicRef":"#node"}}}`), broad, broad, broad, broad},
		{"no schema", vendor, ToolRequest{Tool: "call"}, nil, broad, broad, broad, broad},
		{"a schema planque can't read", vendor, ToolRequest{Tool: "call"}, json.RawMessage(`{"properties":[]}`), broad, broad, broad, broad},
		// The name lists only ever hold more; they're never the control. A tool whose operation
		// field has a name in no list still has no reviewed row, so it falls to default-deny: held,
		// and on K4 with KIFF's mark, served only because KIFF asks the owner on every call.
		{"an operation under a name in no list", vendor, ToolRequest{Tool: "do"}, argSchema("zz"), unreviewed, unreviewed, "", unreviewed},
		{"a method and a path under names in no list", vendor, ToolRequest{Tool: "do"}, json.RawMessage(`{"type":"object","properties":{"zz":{"type":"string"},"yy":{"type":"string"}}}`), unreviewed, unreviewed, "", unreviewed},
		// Off Stripe's server a vendor's tool name earns nothing: its own input decides.
		{"Stripe's read's name, elsewhere, its operation open", vendor, ToolRequest{Tool: stripeRead}, opSchema, broad, broad, broad, broad},
		{"Stripe's write's name, elsewhere, its own operation open", vendor, ToolRequest{Tool: stripeWrite, Fixed: op(stripeRefund), AmountArg: "amount"}, json.RawMessage(`{"type":"object","properties":{"stripe_api_operation_id":{"type":"string"},"operation":{"type":"string"},"amount":{"type":"integer"}}}`), broad, broad, broad, broad},
		{"Stripe's read's name, elsewhere, its operation open by its last part", vendor, ToolRequest{Tool: stripeRead}, stripeOpSchema, broad, broad, broad, broad},
		{"Stripe's read's name, elsewhere, its operation fixed", vendor, ToolRequest{Tool: stripeRead, Fixed: op(stripeGetCharge)}, stripeOpSchema, unreviewed, unreviewed, "", unreviewed},
		// Stripe's own server: the refund connection's reviewed rows.
		{"a reviewed read of a charge", stripeServer, ToolRequest{Tool: stripeRead, Fixed: op(stripeGetCharge)}, nil, link, "", "", link},
		{"the reviewed describing read", stripeServer, ToolRequest{Tool: stripeDetails}, nil, "", "", "", ""},
		{"the reviewed refund", stripeServer, ToolRequest{Tool: stripeWrite, Fixed: op(stripeRefund), AmountArg: "amount"}, nil, money, "", "", money},
		// KIFF's mark never lifts the amount a reviewed money row needs: without it, the Card couldn't count the call.
		{"the reviewed refund, no amount", stripeServer, ToolRequest{Tool: stripeWrite, Fixed: op(stripeRefund)}, nil, money, noAmount, noAmount, money},
		{"the refund's tool fixed to a payout", stripeServer, ToolRequest{Tool: stripeWrite, Fixed: op("PostPayouts"), AmountArg: "amount"}, nil, unreviewed, unreviewed, "", unreviewed},
		// A taf's own reviewed reads: the invoices and the payouts, nothing else.
		{"a reviewed read of the invoices", stripeServer, ToolRequest{Tool: stripeRead, Fixed: op(stripeListInvoices)}, nil, link, "", "", link},
		{"a reviewed read of the payouts", stripeServer, ToolRequest{Tool: stripeRead, Fixed: op(stripeListPayouts)}, nil, "", "", "", ""},
		{"the reads' tool fixed to the payment intents", stripeServer, ToolRequest{Tool: stripeRead, Fixed: op("GetPaymentIntents")}, nil, unreviewed, unreviewed, "", unreviewed},
		{"the reads' tool fixed to the customers", stripeServer, ToolRequest{Tool: stripeRead, Fixed: op("GetCustomers")}, nil, unreviewed, unreviewed, "", unreviewed},
		// A reviewed read never takes expand, which returns a linked object whole (an invoice's customer).
		{"the invoices read, expand an argument", stripeServer, withExpand(invoices, nil, map[string]Argument{"expand": {Path: narrowedParams + ".expand", Type: "array"}}), nil, expands, expands, expands, expands},
		{"the invoices read, expand fixed", stripeServer, withExpand(invoices, fix(narrowedParams+".expand", `["data.customer"]`), nil), nil, expands, expands, expands, expands},
		{"the invoices read, expand inside a fixed object", stripeServer, withExpand(invoices, fix(narrowedParams, `{"limit":10,"expand":["data.customer"]}`), nil), nil, expands, expands, expands, expands},
		{"the invoices read, expand in an object argument's schema", stripeServer, withExpand(invoices, nil, map[string]Argument{"params": {Path: narrowedParams, Type: "object", Schema: json.RawMessage(`{"type":"object","properties":{"expand":{"type":"array"}}}`)}}), nil, expands, expands, expands, expands},
		{"the charge read, expand fixed", stripeServer, withExpand(ToolRequest{Tool: stripeRead, Fixed: op(stripeGetCharge)}, fix(narrowedParams+".expand", `["customer"]`), nil), nil, expands, expands, expands, expands},
		{"the account read, expand an argument (the owner's own account)", stripeServer, withExpand(ToolRequest{Tool: stripeRead, Fixed: op(stripeGetAccount)}, nil, map[string]Argument{"expand": {Path: narrowedParams + ".expand", Type: "string"}}), nil, "", "", "", ""},
		{"the invoices read, its fields taken as one object", stripeServer, withExpand(invoices, nil, map[string]Argument{"params": {Path: narrowedParams, Type: "object"}}), nil, expands, expands, expands, expands},
		{"the payouts read, expand an argument", stripeServer, withExpand(ToolRequest{Tool: stripeRead, Fixed: op(stripeListPayouts)}, nil, map[string]Argument{"expand": {Path: narrowedParams + ".expand", Type: "array"}}), nil, expands, expands, expands, expands},
		{"the payouts read, expand fixed", stripeServer, withExpand(ToolRequest{Tool: stripeRead, Fixed: op(stripeListPayouts)}, fix(narrowedParams+".expand", `["data.destination"]`), nil), nil, expands, expands, expands, expands},
		{"the payouts read, its fields taken as one object", stripeServer, withExpand(ToolRequest{Tool: stripeRead, Fixed: op(stripeListPayouts)}, nil, map[string]Argument{"params": {Path: narrowedParams, Type: "object"}}), nil, expands, expands, expands, expands},
		{"the invoices read with its own arguments", stripeServer, withExpand(invoices, nil, map[string]Argument{"status": {Path: narrowedParams + ".status", Type: "string"}, "customer": {Path: narrowedParams + ".customer", Type: "string"}, "limit": {Path: narrowedParams + ".limit", Type: "integer"}, "starting_after": {Path: narrowedParams + ".starting_after", Type: "string"}}), nil, link, "", "", link},
		{"the payouts read with its own arguments", stripeServer, withExpand(ToolRequest{Tool: stripeRead, Fixed: op(stripeListPayouts)}, nil, map[string]Argument{"status": {Path: narrowedParams + ".status", Type: "string"}, "limit": {Path: narrowedParams + ".limit", Type: "integer"}, "starting_after": {Path: narrowedParams + ".starting_after", Type: "string"}}), nil, "", "", "", ""},
		// A write's operation fixed into the read has no row: a POST or DELETE is never a read.
		{"the reads' tool fixed to creating an invoice", stripeServer, ToolRequest{Tool: stripeRead, Fixed: op("PostInvoices")}, nil, unreviewed, unreviewed, "", unreviewed},
		{"the reads' tool fixed to a payout", stripeServer, ToolRequest{Tool: stripeRead, Fixed: op("PostPayouts")}, nil, unreviewed, unreviewed, "", unreviewed},
		{"the reads' tool fixed to deleting an invoice", stripeServer, ToolRequest{Tool: stripeRead, Fixed: op("DeleteInvoicesInvoice")}, nil, unreviewed, unreviewed, "", unreviewed},
		{"the reads' tool fixed to the refund", stripeServer, ToolRequest{Tool: stripeRead, Fixed: op(stripeRefund)}, nil, unreviewed, unreviewed, "", unreviewed},
		// The same reads through the write, or on another host, have none either.
		{"the invoices read through the write", stripeServer, ToolRequest{Tool: stripeWrite, Fixed: op(stripeListInvoices)}, nil, unreviewed, unreviewed, "", unreviewed},
		{"the invoices read off Stripe's server", vendor, ToolRequest{Tool: stripeRead, Fixed: op(stripeListInvoices)}, stripeOpSchema, unreviewed, unreviewed, "", unreviewed},
		{"the reads' tool fixed to another read", stripeServer, ToolRequest{Tool: stripeRead, Fixed: op("GetBalance")}, nil, unreviewed, unreviewed, "", unreviewed},
		{"the refund under another tool's name", stripeServer, ToolRequest{Tool: "stripe_api_write_v2", Fixed: op(stripeRefund), AmountArg: "amount"}, stripeOpSchema, unreviewed, unreviewed, "", unreviewed},
		{"the refund's tool, open", stripeServer, ToolRequest{Tool: stripeWrite}, nil, broad, broad, broad, broad},
	} {
		for _, k := range []struct {
			s    *Server
			want string
			what string
		}{{asks, c.asks, "the live floor"}} {
			// Every account is on K4 with KIFF's mark: the off, k4 and
			// offAsk columns are states no account is in any more.
			got := k.s.moneyFloor(tenant, c.server, c.tool, c.schema, byServer)
			if (k.want == "") != (got == "") || !strings.Contains(got, k.want) {
				t.Errorf("%s, %s: %q, want %q", c.name, k.what, got, k.want)
			}
		}
	}
	// Qonto's host keeps its own reviewed list, by name: a reviewed read is
	// served, the same read renamed isn't, and a bank's approval never is.
	if !off.served(tenant, qontoServer, "list_transactions") {
		t.Error("a reviewed Qonto read isn't served")
	}
	for _, name := range []string{"list_transactions_v2", "listTransactions", "approve_request"} {
		if off.served(tenant, qontoServer, name) {
			t.Errorf("%s is served on Qonto's host", name)
		}
	}
	// A money row asked with no declared amount is refused with what it
	// lacks (amount_argument), which Coach adds and asks again with, never
	// as a tool planque doesn't serve, which reads as final: the owner's
	// Refunds was told it can't be done. With the amount, it's served.
	refund := ToolRequest{Tool: stripeWrite, Fixed: op(stripeRefund)}
	if r := asks.floorCheck(tenant, stripeServer, []ToolRequest{refund}, "tools", notListed, nil); r == nil || r.Code != refAmountArgument || r.Field != "amount_argument" || !strings.Contains(r.Msg, noAmount) {
		t.Fatalf("the refund with no amount: %+v", r)
	}
	refund.AmountArg = "amount"
	if r := asks.floorCheck(tenant, stripeServer, []ToolRequest{refund}, "tools", notListed, nil); r != nil {
		t.Fatalf("the refund with its amount: %+v", r)
	}
	// Every other hold stays a tool planque doesn't serve.
	if r := asks.floorCheck(tenant, stripeServer, []ToolRequest{{Tool: stripeWrite}}, "tools", byServer, []CatalogTool{{Name: stripeWrite}}); r == nil || r.Code != refToolNotServed {
		t.Fatalf("the refund's tool, open: %+v", r)
	}
	// A schema the server listed reaches the check, by the tool's name.
	if r := asks.floorCheck(tenant, vendor, []ToolRequest{{Tool: "run"}}, "tool", byServer, []CatalogTool{{Name: "run", InputSchema: opSchema}}); r == nil {
		t.Fatal("a tool naming its operation, with its listed schema: served")
	}
	// A tool the listing doesn't have has no schema: held. Before any
	// listing (a request before its sign-in), whether it's broad waits for
	// the listing, and nothing is served until then.
	if r := asks.floorCheck(tenant, vendor, []ToolRequest{{Tool: "run"}}, "tool", byServer, []CatalogTool{{Name: "other", InputSchema: argSchema("query")}}); r == nil || !strings.Contains(r.Msg, broad) {
		t.Fatalf("a tool the listing doesn't have: %+v", r)
	}
	if r := asks.floorCheck(tenant, vendor, []ToolRequest{{Tool: "run"}}, "tools", notListed, nil); r != nil {
		t.Fatalf("a request before any listing: %+v", r)
	}
	// Listed and granted, the tool is judged by the vendor's own listing,
	// never by the narrowed schema planque shows the agent, which leaves
	// out what's fixed; with neither, it's held.
	narrowed := GrantedTool{ToolRequest: ToolRequest{Tool: "http_request", Fixed: fix("method", `"GET"`), Arguments: map[string]Argument{"path": {Path: "path", Type: "string"}}},
		InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"additionalProperties":false}`)}
	g := &Grant{Tenant: tenant, Request: Request{Server: vendor}, Catalog: []CatalogTool{{Name: "http_request", InputSchema: httpSchema}}}
	if asks.servedTool(g, narrowed) {
		t.Fatal("a method fixed and its path open, by the vendor's listing: served")
	}
	g.Catalog = nil
	if asks.servedTool(g, narrowed) {
		t.Fatal("a narrowed tool with no listing: served")
	}
	narrowed.Fixed = fix("method", `"GET"`, "path", `"/v1/charges"`)
	narrowed.Arguments = nil
	g.Catalog = []CatalogTool{{Name: "http_request", InputSchema: httpSchema}}
	if !asks.servedTool(g, narrowed) {
		t.Fatal("a method and a path both fixed, by the vendor's listing: held")
	}
}

// Listed: a server with no reviewed rows lists its tools for KIFF to ask on
// each call; Stripe's own server lists the reviewed rows' tools. A bank's
// approval is never listed, on any host.
func TestWhatAServerLists(t *testing.T) {
	const server = "https://mcp.vendor.example/mcp"
	listed := []mcpTool{{Name: "list_charges"}, {Name: "create_refund"}, {Name: "approve_request"}, {Name: "send_invoice"}}
	names := func(s *Server, server string, listed []mcpTool) []string {
		var out []string
		for _, t := range s.servedFor(tenant, server, listed) {
			out = append(out, t.Name)
		}
		return out
	}
	if got := names(&Server{}, server, listed); !slices.Equal(got, []string{"list_charges", "create_refund", "send_invoice"}) {
		t.Fatalf("KIFF asking: %v", got)
	}
	stripe := []mcpTool{{Name: stripeDetails}, {Name: stripeRead}, {Name: stripeWrite}, {Name: "create_customer"}}
	if got := names(&Server{}, stripeServer, stripe); !slices.Equal(got, []string{stripeDetails, stripeRead, stripeWrite, "create_customer"}) {
		t.Fatalf("Stripe's own server: %v", got)
	}
}

// Asked for and called with no reviewed row: served with no declared amount,
// for KIFF to ask on each call (its default-deny, on every account); planque
// only serves.
func TestAnUnreviewedToolIsServedForKIFFToAsk(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{map[string]any{"tool": "create_refund", "title": "Refund a charge"}}}, nil, "k_setup"); st != 201 {
		t.Fatalf("asked with no amount: %d %v", st, out)
	}
	e = newEnv(t)
	e.connectedRefunds()
	if got := e.refund(); got != "allowed" {
		t.Fatalf("called: %s", got)
	}
}

// A catalog is stored under the money floor's rule, the same string it had
// while K4 and KIFF's mark were switches, so no stored catalog is listed again.
func TestACatalogKeepsTheFloorsRule(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	id := e.listedGrant()
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if g.CatalogRule != moneyFloorRule+":k4:asks" || !slices.ContainsFunc(g.Catalog, func(c CatalogTool) bool { return c.Name == "list_charges" }) {
		t.Fatalf("listed: %q %v", g.CatalogRule, g.Catalog)
	}
}

// Each money_apps.json row, on a proof test account: a test_key_only app
// takes a key in test mode only, by an API-key grant, and connects no other
// way; a refused app connects no way at all.
func TestEachMoneyAppRowOnAProofTestAccount(t *testing.T) {
	s := &Server{ProofTestTenants: map[string]bool{"t_proof": true}}
	if len(moneyApps) == 0 {
		t.Fatal("no rows")
	}
	for _, a := range moneyApps {
		for _, h := range a.MCPHosts {
			if got := s.testTenantSignIn("t_proof", KindVendorSignIn, "https://"+h+"/mcp"); got == nil || got.App != a.App {
				t.Errorf("%s: a sign-in to %s isn't refused", a.App, h)
			}
			if s.testTenantSignIn("t_other", KindVendorSignIn, "https://"+h+"/mcp") != nil {
				t.Errorf("%s: another account's sign-in to %s refused", a.App, h)
			}
		}
		for _, tk := range a.Toolkits {
			if got := s.testTenantManaged("t_proof", tk); got == nil || got.App != a.App {
				t.Errorf("%s: its managed app %s isn't refused", a.App, tk)
			}
		}
		for _, h := range a.APIHosts {
			g := &Grant{Tenant: "t_proof", Request: Request{Kind: KindAPIKey, API: &APIRequest{Base: "https://" + h + "/v1"}}}
			switch a.TestAccount {
			case moneyRefused:
				if why := s.testTenantKeyRefusal(g, "any_key"); !strings.Contains(why, a.App) {
					t.Errorf("%s: a key to %s taken: %q", a.App, h, why)
				}
			case moneyTestKeyOnly:
				for _, p := range a.TestKeyPrefixes {
					if why := s.testTenantKeyRefusal(g, p+"abc123"); why != "" {
						t.Errorf("%s: a test key %s… refused: %q", a.App, p, why)
					}
				}
				for _, p := range a.LiveKeyPrefixes {
					if why := s.testTenantKeyRefusal(g, p+"live_abc123"); !strings.Contains(why, "test mode") {
						t.Errorf("%s: a live key %s… taken: %q", a.App, p, why)
					}
				}
			default:
				t.Errorf("%s: test_account %q", a.App, a.TestAccount)
			}
		}
	}
}

// stripeReadRoutes are the method and path of each reviewed Stripe read, as
// Stripe's own API description has them (spec3.json, version
// 2026-09-30.endive). Every read row must be here, and a GET: a row added
// without its route fails, so a reviewer reads it against Stripe's spec.
var stripeReadRoutes = map[string]string{
	stripeGetAccount:   "GET /v1/accounts/{account}",
	stripeGetCharge:    "GET /v1/charges/{charge}",
	stripeListRefunds:  "GET /v1/refunds",
	stripeListInvoices: "GET /v1/invoices",
	stripeListPayouts:  "GET /v1/payouts",
}

func TestEachReviewedStripeReadIsAGET(t *testing.T) {
	for op, money := range stripeReviewed[stripeRead] {
		route, ok := stripeReadRoutes[op]
		if !ok {
			t.Errorf("%s: a read row with no route from Stripe's spec", op)
			continue
		}
		if !strings.HasPrefix(route, "GET /v1/") || money {
			t.Errorf("%s: %q, money %v: a read row is a GET and moves no money", op, route, money)
		}
	}
	for op := range stripeReadRoutes {
		if _, ok := stripeReviewed[stripeRead][op]; !ok {
			t.Errorf("%s: a route with no row", op)
		}
	}
}
