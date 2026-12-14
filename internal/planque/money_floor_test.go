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
	off, k4 := &Server{}, &Server{K4All: true}
	asks, asksOffK4 := &Server{K4All: true, KIFFDenyAll: true}, &Server{KIFFDenyAll: true}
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
		}{{off, c.off, "off K4"}, {k4, c.k4, "on K4"}, {asks, c.asks, "on K4, KIFF asking"}, {asksOffK4, c.offAsk, "off K4, KIFF asking"}} {
			got := k.s.moneyFloor(tenant, c.server, c.tool, c.schema, true)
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
	// The refusal says what would be served, as a refusal does.
	r := off.floorCheck(tenant, vendor, []ToolRequest{{Tool: "list_items"}}, "tools", nil)
	if r == nil || r.Code != refToolNotServed || r.Tool != "list_items" || r.Field != "tools" || r.Want == "" {
		t.Fatalf("refusal: %+v", r)
	}
	// A schema the server listed reaches the check, by the tool's name.
	if r := asks.floorCheck(tenant, vendor, []ToolRequest{{Tool: "run"}}, "tool", []CatalogTool{{Name: "run", InputSchema: opSchema}}); r == nil {
		t.Fatal("a tool naming its operation, with its listed schema: served")
	}
	// A tool the listing doesn't have has no schema: held. Before any
	// listing (a request before its sign-in), whether it's broad waits for
	// the listing, and nothing is served until then.
	if r := asks.floorCheck(tenant, vendor, []ToolRequest{{Tool: "run"}}, "tool", []CatalogTool{{Name: "other", InputSchema: argSchema("query")}}); r == nil || !strings.Contains(r.Msg, broad) {
		t.Fatalf("a tool the listing doesn't have: %+v", r)
	}
	if r := asks.floorCheck(tenant, vendor, []ToolRequest{{Tool: "run"}}, "tools", nil); r != nil {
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

// KIFF's mark is read so that a value planque can't read marks no account:
// the floor then stays held, and planque still starts.
func TestKIFFsMarkIsReadOrHeld(t *testing.T) {
	for _, c := range []struct {
		v       string
		all, ok bool
		tenants []string
	}{{"on", true, true, nil}, {"tenants:t_a,t_b", false, true, []string{"t_a", "t_b"}}, {"", false, true, nil},
		{"yes", false, false, nil}, {"tenants:", false, false, nil}} {
		all, tenants, ok := KIFFDefaultDenyFrom(c.v)
		if all != c.all || ok != c.ok || len(tenants) != len(c.tenants) {
			t.Errorf("%q: %v %v %v", c.v, all, tenants, ok)
		}
		for _, id := range c.tenants {
			if !tenants[id] {
				t.Errorf("%q: %s not marked", c.v, id)
			}
		}
		s := &Server{K4All: true, KIFFDenyAll: all, KIFFDenyTenants: tenants}
		if served := s.moneyFloor("t_a", "https://mcp.vendor.example/mcp", ToolRequest{Tool: "list_items"}, json.RawMessage(`{"type":"object","properties":{}}`), true) == ""; served != (c.ok && (c.all || len(c.tenants) > 0)) {
			t.Errorf("%q: served %v", c.v, served)
		}
	}
	s := &Server{K4All: true, KIFFDenyTenants: map[string]bool{"t_a": true}}
	if !s.KIFFDefaultDenyFor("t_a") || s.KIFFDefaultDenyFor("t_b") {
		t.Fatal("KIFF's mark by account")
	}
}

// K4 is KIFF's: every account, or the ones named, as KIFF_K4_TENANTS.
func TestK4IsReadFromPlanqueK4(t *testing.T) {
	all, tenants, err := K4From("on")
	if err != nil || !all || len(tenants) != 0 {
		t.Fatalf("on: %v %v %v", all, tenants, err)
	}
	all, tenants, err = K4From("tenants:t_a,t_b")
	if err != nil || all || !tenants["t_a"] || !tenants["t_b"] || len(tenants) != 2 {
		t.Fatalf("tenants: %v %v %v", all, tenants, err)
	}
	if all, tenants, err = K4From(""); err != nil || all || len(tenants) != 0 {
		t.Fatalf("unset: %v %v %v", all, tenants, err)
	}
	if _, _, err := K4From("yes"); err == nil {
		t.Fatal("a value it can't read was taken")
	}
	s := &Server{K4Tenants: map[string]bool{"t_a": true}}
	if !s.K4For("t_a") || s.K4For("t_b") {
		t.Fatal("K4 by account")
	}
}

// Listed: on a server with no reviewed rows nothing is listed until KIFF
// asks on each call there, on K4; Stripe's own server lists the reviewed
// rows' tools. A bank's approval is never listed, on any host.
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
	for _, s := range []*Server{{}, {K4All: true}, {KIFFDenyAll: true}} {
		if got := names(s, server, listed); len(got) != 0 || listed[1].Name != "create_refund" {
			t.Fatalf("%+v: %v (the server's list: %v)", s, got, listed)
		}
	}
	if got := names(&Server{K4All: true, KIFFDenyAll: true}, server, listed); !slices.Equal(got, []string{"list_charges", "create_refund", "send_invoice"}) {
		t.Fatalf("on K4, KIFF asking: %v", got)
	}
	stripe := []mcpTool{{Name: stripeDetails}, {Name: stripeRead}, {Name: stripeWrite}, {Name: "create_customer"}}
	if got := names(&Server{}, stripeServer, stripe); !slices.Equal(got, []string{stripeDetails, stripeRead, stripeWrite}) {
		t.Fatalf("Stripe's own server: %v", got)
	}
}

// Asked for, added and called, with no reviewed row: served with no declared
// amount while KIFF marks the account as asking on each call (on K4), and once
// the mark goes, or the account leaves K4, refused at each, reads included,
// without reaching the vendor. KIFF's ask on every call is KIFF's own (its
// default-deny); planque only serves.
func TestAnUnreviewedToolIsServedOnlyWhileKIFFAsks(t *testing.T) {
	// With the mark, a tool is asked for with no declared amount.
	e := newEnv(t)
	e.enrol()
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{map[string]any{"tool": "create_refund", "title": "Refund a charge"}}}, nil, "k_setup"); st != 201 {
		t.Fatalf("asked with no amount, KIFF asking: %d %v", st, out)
	}
	for _, leave := range []struct {
		what string
		set  func(*Server)
	}{{"KIFF's mark gone", func(s *Server) { s.KIFFDenyAll = false }}, {"off K4, KIFF asking", func(s *Server) { s.K4All = false }}} {
		e := newEnv(t)
		id := e.connectedRefunds()
		if got := e.refund(); got != "allowed" {
			t.Fatalf("KIFF asking: %s", got)
		}
		leave.set(e.s)
		before := e.vendor.CallCount()
		res, err := e.kiff.Call(context.Background(), "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
		if err != nil || !strings.Contains(string(res.Result), CodeToolNotServed) || e.vendor.CallCount() != before {
			t.Fatalf("%s, approved before: %+v %v (%d calls, was %d)", leave.what, res, err, e.vendor.CallCount(), before)
		}
		refund := map[string]any{"tool": "create_refund", "title": "Refund a charge", "name": "refund_again", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2}
		if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{refund}}, nil, "k_setup"); st != 400 || !strings.Contains(out["error"].(string), "create_refund") {
			t.Fatalf("%s, added: %d %v", leave.what, st, out)
		}
		for _, tool := range []map[string]any{
			{"tool": "create_refund", "title": "Refund a charge", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2},
			{"tool": "list_charges", "title": "List charges", "read_only": true},
		} {
			st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{tool}}, nil, "k_setup")
			if st != 400 || out["code"] != refToolNotServed || out["tool"] != tool["tool"] || !strings.Contains(out["error"].(string), "no reviewed row") {
				t.Fatalf("%s, %s asked: %d %v", leave.what, tool["tool"], st, out)
			}
		}
	}
}

// A catalog listed while KIFF asks on each call is listed again once the mark
// goes: the server's tools leave the list it's chosen from.
func TestACatalogIsListedAgainWhenKIFFsMarkChanges(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	id := e.listedGrant()
	ctx := context.Background()
	g, err := e.s.loadGrant(ctx, tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if g.CatalogRule != moneyFloorRule+":k4:asks" || !slices.ContainsFunc(g.Catalog, func(c CatalogTool) bool { return c.Name == "list_charges" }) {
		t.Fatalf("listed, KIFF asking: %q %v", g.CatalogRule, g.Catalog)
	}
	e.s.KIFFDenyAll = false
	read := map[string]any{"tool": "list_charges", "title": "List charges", "read_only": true}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{read}}, nil, "k_setup"); st != 400 {
		t.Fatalf("a read with no reviewed row, the mark gone: %d %v", st, out)
	}
	if g, err = e.s.loadGrant(ctx, tenant, id); err != nil {
		t.Fatal(err)
	}
	if g.CatalogRule != moneyFloorRule+":k4" || len(g.Catalog) != 0 {
		t.Fatalf("kept under %q: %v", g.CatalogRule, g.Catalog)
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

// Every account is only the exact word on (spaces around it aside), on both
// settings: a value in another case, or one that starts with on, marks no
// account. PLANQUE_K4 refuses to start on it; the mark leaves every account
// held.
func TestOnlyTheExactWordOnCoversEveryAccount(t *testing.T) {
	for _, v := range []string{"ON", "On", "oN", "online", "on,", "on;", "onn", "on tenants:t_a", "o n", "yes", "true", "1", "all", "*"} {
		if all, _, err := K4From(v); all || err == nil {
			t.Errorf("PLANQUE_K4=%q: every account %v, refused %v", v, all, err != nil)
		}
		if all, tenants, ok := KIFFDefaultDenyFrom(v); all || ok || len(tenants) != 0 {
			t.Errorf("PLANQUE_KIFF_DEFAULT_DENY=%q: every account %v, read %v, %d named", v, all, ok, len(tenants))
		}
	}
	for _, v := range []string{"on", " on", "on\n", "\ton "} {
		if all, _, err := K4From(v); !all || err != nil {
			t.Errorf("PLANQUE_K4=%q: every account %v, %v", v, all, err)
		}
		if all, _, ok := KIFFDefaultDenyFrom(v); !all || !ok {
			t.Errorf("PLANQUE_KIFF_DEFAULT_DENY=%q: every account %v, read %v", v, all, ok)
		}
	}
}
