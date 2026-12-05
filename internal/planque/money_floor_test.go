package planque

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// The money floor, read tool by tool on a route that isn't managed: a tool
// that moves money is served only on K4 and only with a declared amount; a
// broad tool is held unless narrowed; Qonto's reviewed host keeps its list.
func TestTheMoneyFloorReadsEachTool(t *testing.T) {
	const server = "https://mcp.vendor.example/mcp"
	off, on := &Server{}, &Server{K4All: true}
	fixed := func(op string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"stripe_api_operation_id": json.RawMessage(`"` + op + `"`)}
	}
	opSchema := json.RawMessage(`{"type":"object","properties":{"operation":{"type":"string"},"body":{"type":"object"}}}`)
	httpSchema := json.RawMessage(`{"type":"object","properties":{"method":{"type":"string"},"path":{"type":"string"}}}`)
	pathSchema := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)
	argSchema := func(name string) json.RawMessage {
		return json.RawMessage(`{"type":"object","properties":{"` + name + `":{"type":"string"}}}`)
	}
	for _, c := range []struct {
		name    string
		tool    ToolRequest
		schema  json.RawMessage
		off, on string // the start of why it's held, or "" when served
	}{
		{"a refund with no amount", ToolRequest{Tool: "create_refund"}, nil, "create_refund moves money, and on this account", "create_refund moves money with no declared amount"},
		{"a refund with its amount", ToolRequest{Tool: "create_refund", AmountArg: "amount"}, nil, "create_refund moves money, and on this account", ""},
		{"a camelCase payout", ToolRequest{Tool: "createPayout", AmountArg: "amount"}, nil, "createPayout moves money", ""},
		{"a read of refunds", ToolRequest{Tool: "list_refunds"}, nil, "", ""},
		{"a read behind an API version", ToolRequest{Tool: "v2ListInvoicePayments"}, nil, "", ""},
		{"a write that moves no money", ToolRequest{Tool: "send_invoice"}, nil, "", ""},
		{"a broad write, open", ToolRequest{Tool: "stripe_api_write"}, nil, "stripe_api_write picks the operation it calls", "stripe_api_write picks the operation it calls"},
		{"a broad write narrowed to a payout, no amount", ToolRequest{Tool: "stripe_api_write", Fixed: fixed("PostPayouts")}, nil, "stripe_api_write moves money, and on this account", "stripe_api_write moves money with no declared amount"},
		{"a broad write narrowed to a payout, its amount", ToolRequest{Tool: "stripe_api_write", Fixed: fixed("PostPayouts"), AmountArg: "amount"}, nil, "stripe_api_write moves money, and on this account", ""},
		{"a broad write narrowed to a send", ToolRequest{Tool: "stripe_api_write", Fixed: fixed("PostInvoicesInvoiceSend")}, nil, "", ""},
		{"a broad read, open", ToolRequest{Tool: "stripe_api_read"}, nil, "", ""},
		{"a broad read narrowed to a read of charges", ToolRequest{Tool: "stripe_api_read", Fixed: fixed("GetCharges")}, nil, "", ""},
		{"a tool that names its operation", ToolRequest{Tool: "run"}, opSchema, "run picks the operation it calls", "run picks the operation it calls"},
		{"the same, the operation fixed", ToolRequest{Tool: "run", Fixed: map[string]json.RawMessage{"operation": json.RawMessage(`"list_items"`)}}, opSchema, "", ""},
		{"the same, fixed to a transfer", ToolRequest{Tool: "run", Fixed: map[string]json.RawMessage{"operation": json.RawMessage(`"create_transfer"`)}}, opSchema, "run moves money, and on this account", "run moves money with no declared amount"},
		{"a method and a path", ToolRequest{Tool: "http_request"}, httpSchema, "http_request picks the operation it calls", "http_request picks the operation it calls"},
		{"a path alone", ToolRequest{Tool: "fetch_page"}, pathSchema, "", ""},
		{"a tool that names another tool", ToolRequest{Tool: "execute"}, argSchema("tool_slug"), "execute picks the operation it calls", "execute picks the operation it calls"},
		{"a tool that names an action", ToolRequest{Tool: "do"}, argSchema("action"), "do picks the operation it calls", "do picks the operation it calls"},
		{"a command", ToolRequest{Tool: "cli"}, argSchema("command"), "cli picks the operation it calls", "cli picks the operation it calls"},
		{"a function", ToolRequest{Tool: "invoke"}, argSchema("function"), "invoke picks the operation it calls", "invoke picks the operation it calls"},
		{"a GraphQL mutation", ToolRequest{Tool: "graphql_write"}, argSchema("mutation"), "graphql_write picks the operation it calls", "graphql_write picks the operation it calls"},
		{"a search by query", ToolRequest{Tool: "search_issues"}, argSchema("query"), "", ""},
	} {
		for _, k := range []struct {
			s    *Server
			want string
			what string
		}{{off, c.off, "off K4"}, {on, c.on, "on K4"}} {
			got := k.s.moneyFloor(tenant, server, c.tool, c.schema)
			if (k.want == "") != (got == "") || !strings.HasPrefix(got, k.want) {
				t.Errorf("%s, %s: %q, want %q…", c.name, k.what, got, k.want)
			}
		}
		// Qonto's host keeps its own reviewed list, whatever the floor says.
		if got := off.moneyFloor(tenant, qontoServer, c.tool, c.schema); got != "" {
			t.Errorf("%s on Qonto's host: %q", c.name, got)
		}
	}
	// The refusal says what would be served, as a refusal does.
	r := off.floorCheck(tenant, server, []ToolRequest{{Tool: "list_charges"}, {Tool: "create_refund", AmountArg: "amount"}}, "tools", nil)
	if r == nil || r.Code != refToolNotServed || r.Tool != "create_refund" || r.Field != "tools" || r.Want == "" {
		t.Fatalf("refusal: %+v", r)
	}
	// A schema the server listed reaches the check, by the tool's name.
	if r := on.floorCheck(tenant, server, []ToolRequest{{Tool: "run"}}, "tool", []CatalogTool{{Name: "run", InputSchema: opSchema}}); r == nil {
		t.Fatal("a tool naming its operation, with its listed schema: served")
	}
}

// K4 is KIFF's: every account, or the ones named, as KIFF_K4_TENANTS.
// A name that starts with a read verb and goes on to act moves money, and so
// do money acts said in other words; a read of money stays a read.
func TestMoneyIsReadInEveryWord(t *testing.T) {
	for _, name := range []string{"get_or_create_payment", "get_or_create_refund", "fetch_then_payout", "query_and_charge",
		"send_money", "wire", "create_ach", "top_up", "topup", "settle", "reverse_transaction", "createWireTransfer", "remit"} {
		if !connector.MovesMoney(connector.SplitWords(name)) {
			t.Errorf("%s: read as no money", name)
		}
	}
	for _, name := range []string{"list_refunds", "get_charge", "list_charges_and_refunds", "v2ListInvoicePayments", "search_payouts",
		"send_invoice", "reverse_geocode", "get_balance"} {
		if connector.MovesMoney(connector.SplitWords(name)) {
			t.Errorf("%s: read as money", name)
		}
	}
}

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

// Listed: off K4, a tool that moves money by its name isn't in what a server
// serves; on K4 it is, for a request to declare its amount. A bank's approval
// is never listed, on any host.
func TestWhatAServerListsOffAndOnK4(t *testing.T) {
	const server = "https://mcp.vendor.example/mcp"
	listed := []mcpTool{{Name: "list_charges"}, {Name: "create_refund"}, {Name: "createTransfer"}, {Name: "approve_request"}, {Name: "send_invoice"}}
	names := func(s *Server) []string {
		var out []string
		for _, t := range s.servedFor(tenant, server, listed) {
			out = append(out, t.Name)
		}
		return out
	}
	if got := names(&Server{}); !slices.Equal(got, []string{"list_charges", "send_invoice"}) || listed[1].Name != "create_refund" {
		t.Fatalf("off K4: %v (the server's list: %v)", got, listed)
	}
	if got := names(&Server{K4All: true}); !slices.Equal(got, []string{"list_charges", "create_refund", "createTransfer", "send_invoice"}) {
		t.Fatalf("on K4: %v", got)
	}
}

// Asked for, added and called: off K4 a tool that moves money is refused at
// each, and a grant approved on K4 stops being sent once the account leaves
// it, without reaching the vendor.
func TestAMoneyToolOffK4IsNeverAskedAddedOrSent(t *testing.T) {
	e := newEnv(t)
	id := e.connectedRefunds()
	if got := e.refund(); got != "allowed" {
		t.Fatalf("on K4, with its amount: %s", got)
	}
	e.s.K4All = false
	before := e.vendor.CallCount()
	res, err := e.kiff.Call(context.Background(), "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
	if err != nil || !strings.Contains(string(res.Result), CodeToolNotServed) || e.vendor.CallCount() != before {
		t.Fatalf("off K4, approved before: %+v %v (%d calls, was %d)", res, err, e.vendor.CallCount(), before)
	}
	// Added to a grant: refused. Its catalog is listed again under the rule
	// off K4 first, so the tool isn't one to choose from any more.
	refund := map[string]any{"tool": "create_refund", "title": "Refund a charge", "name": "refund_again", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{refund}}, nil, "k_setup"); st != 400 || !strings.Contains(out["error"].(string), "create_refund") {
		t.Fatalf("added off K4: %d %v", st, out)
	}
	// Asked for in a new grant: refused before any sign-in.
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{map[string]any{"tool": "create_refund", "title": "Refund a charge", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2}}}, nil, "k_setup")
	if st != 400 || out["code"] != refToolNotServed || out["tool"] != "create_refund" || !strings.Contains(out["error"].(string), "on this account") {
		t.Fatalf("asked off K4: %d %v", st, out)
	}
	// Its reads still work.
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{map[string]any{"tool": "list_charges", "title": "List charges", "read_only": true}}}, nil, "k_setup"); st != 201 {
		t.Fatalf("a read off K4: %d %v", st, out)
	}
}

// A catalog listed under the floor's rule on K4 is listed again once the
// account leaves K4: the money tools leave the list it's chosen from.
func TestACatalogIsListedAgainWhenK4Changes(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	id := e.listedGrant()
	ctx := context.Background()
	g, err := e.s.loadGrant(ctx, tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if g.CatalogRule != moneyFloorRule+":k4" || !slices.ContainsFunc(g.Catalog, func(c CatalogTool) bool { return c.Name == "create_refund" }) {
		t.Fatalf("listed on K4: %q %v", g.CatalogRule, g.Catalog)
	}
	e.s.K4All = false
	read := map[string]any{"tool": "list_charges", "title": "List charges", "read_only": true}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{read}}, nil, "k_setup"); st != 200 {
		t.Fatalf("tools off K4: %d %v", st, out)
	}
	if g, err = e.s.loadGrant(ctx, tenant, id); err != nil {
		t.Fatal(err)
	}
	if g.CatalogRule != moneyFloorRule {
		t.Fatalf("kept under %q", g.CatalogRule)
	}
	for _, c := range g.Catalog {
		if c.Name == "create_refund" || c.Name == "payout_balance" {
			t.Fatalf("%s still listed off K4", c.Name)
		}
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
