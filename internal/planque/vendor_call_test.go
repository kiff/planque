package planque

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/cloud/contract"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/openapi"
)

// Where a call goes is said only where it's one address, as it's sent. KIFF reads the same cases.
func TestWhereACallGoesIsSaidAsItsSent(t *testing.T) {
	b, err := os.ReadFile("testdata/where-a-call-goes.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name, Base, Method, Path string
			Calls                    *kiff.VendorCall
		}
	}
	if err := json.Unmarshal(b, &file); err != nil || len(file.Cases) == 0 {
		t.Fatalf("%d cases, %v", len(file.Cases), err)
	}
	for _, c := range file.Cases {
		t.Run(c.Name, func(t *testing.T) {
			g := &Grant{Request: Request{API: &APIRequest{Base: c.Base}}}
			tool := GrantedTool{Method: c.Method, Path: c.Path}
			got := vendorCallOf(g, tool.ToolRequest, tool.Method, tool.Path)
			if mustJSONString(got) != mustJSONString(c.Calls) {
				t.Fatalf("%s, want %s", mustJSONString(got), mustJSONString(c.Calls))
			}
			if got == nil {
				return
			}
			// What openapi sends for it is that address.
			op, args := openapi.Operation{Method: c.Method, Path: c.Path}, map[string]any{}
			for _, m := range pathParameter.FindAllString(c.Path, -1) {
				name := strings.Trim(m, "{}")
				op.Params, args[name] = append(op.Params, openapi.Param{Name: name, In: "path", Required: true}), "in_1"
			}
			if method, target, _, err := op.Request(c.Base, args); err != nil || !goesTo(got, method, target) {
				t.Errorf("sent %s %s (%v)", method, target, err)
			}
			for name, other := range map[string]*Grant{
				"a managed app":         {Request: Request{API: &APIRequest{Base: c.Base}, Connector: &ConnectorRequest{}}},
				"a vendor's own server": {Request: Request{Server: c.Base}},
				"a bot's token":         {Request: Request{API: &APIRequest{Base: c.Base, URL: TelegramDescription}}},
			} {
				if got := vendorCallOf(other, tool.ToolRequest, tool.Method, tool.Path); got != nil {
					t.Errorf("%s says %+v", name, got)
				}
			}
		})
	}
}

// A call that would go anywhere but where KIFF was told isn't that call: another method, host, port or part, one part more or
// less, or nothing in a part that's filled in.
func TestACallElsewhereIsAnotherCall(t *testing.T) {
	said := &kiff.VendorCall{Method: "POST", Address: "api.stripe.com/v1/invoices/{}/finalize"}
	const at = "https://api.stripe.com/v1/invoices/"
	for target, want := range map[string]bool{
		at + "in_1/finalize": true, at + "in_1%2Fpay/finalize": true, "https://api.stripe.com:443/v1/invoices/in_1/finalize": true,
		at + "in_1/pay": false, at + "in_1": false, at + "in_1/finalize/": false, at + "in_1/x/finalize": false, at + "/finalize": false,
		at + "../finalize": false, at + "in_1/Finalize": false, "https://api.stripe.com.example/v1/invoices/in_1/finalize": false,
		"https://api.stripe.com:8443/v1/invoices/in_1/finalize": false,
	} {
		if got := goesTo(said, "POST", target); got != want {
			t.Errorf("%s: %v", target, got)
		}
	}
	if goesTo(said, "DELETE", at+"in_1/finalize") {
		t.Error("another method goes there too")
	}
}

// KIFF is told the call when the tool is made, with the field that a held act holds; what the taf fills in can't take it one part
// further; and a description that names another call by that name sends nothing.
func TestAKeysCallGoesWhereKIFFWasTold(t *testing.T) {
	e, v := stripeShop(t)
	host := strings.TrimPrefix(v.URL, "http://")
	one := func(op, name string, args, fixed fields) map[string]any {
		return map[string]any{"tool": op, "name": name, "title": "Do " + name, "arguments": args, "fixed_arguments": fixed}
	}
	st, out := e.askAPIGrant(v, []map[string]any{
		one("PostInvoices", "make_draft", fields{"customer": arg("customer", "string")}, fields{"auto_advance": false}),
		one("PostInvoicesInvoiceFinalize", "finalise", fields{"invoice": arg("invoice", "string")}, fields{"auto_advance": false}),
		one("PostInvoicesInvoice", "change_draft", fields{"invoice": arg("invoice", "string"), "text": arg("description", "string")}, nil),
	}, nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.giveKey(id, out["digest"].(string), v.key); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("key: %d %v", st, out)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	listed := e.s.relayTools(t.Context(), g)
	for name, want := range map[string]struct{ address, fixed string }{
		"make_draft":   {"/v1/invoices", `{"auto_advance":"false"}`},
		"finalise":     {"/v1/invoices/{}/finalize", `{"auto_advance":"false"}`},
		"change_draft": {"/v1/invoices/{}", ""},
	} {
		c, ok := e.kiff.Connection(tenant, name)
		if !ok || c.Calls == nil || *c.Calls != (kiff.VendorCall{Method: "POST", Address: host + want.address}) || string(c.FixedArgs) != want.fixed {
			t.Errorf("%s: %s, fixed %s", name, mustJSONString(c.Calls), c.FixedArgs)
		}
		i := slices.IndexFunc(listed, func(l mcp.Tool) bool { return l.Name == name })
		if got, why := contract.CheckRelayFixed(c.FixedArgs, listed[i].InputSchema, IdempotencyArg); why != "" || string(got) != want.fixed {
			t.Errorf("KIFF keeps %s of %s: %s", got, name, why)
		}
	}
	e.kiff.Cards["k_taf"]["finalise"] = 0
	// As KIFF sends it, with what it holds.
	finalise := func(invoice string) fakes.CallResult {
		res, err := e.kiff.Call(t.Context(), "k_taf", "finalise", map[string]any{"invoice": invoice, "auto_advance": "false"})
		if err != nil || res.Decision != "allowed" {
			t.Fatalf("%q: %+v %v", invoice, res, err)
		}
		return res
	}
	for value, sent := range map[string]string{"in_1": "in_1", "in_1/pay": "in_1%2Fpay", "in_1%2Fpay": "in_1%252Fpay", "in_1?x=1": "in_1%3Fx=1", "in_1#x": "in_1%23x", "..": "", ".": "", "": ""} {
		before := len(v.seen())
		res := finalise(value)
		calls := v.seen()[before:]
		if sent == "" {
			if len(calls) != 0 {
				t.Errorf("%q was sent to %+v", value, calls)
			}
			continue
		}
		if len(calls) != 1 || calls[0].Escaped != "/v1/invoices/"+sent+"/finalize" || calls[0].Body["auto_advance"] != false {
			t.Errorf("%q: %+v, %s", value, calls, res.Result)
		}
	}
	// The description that's kept names another call by the tool's name.
	snap, err := e.s.loadSnapshot(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	for i := range snap.Operations {
		if snap.Operations[i].Name == "PostInvoicesInvoiceFinalize" {
			snap.Operations[i].Path = "/invoices/{invoice}/pay"
		}
	}
	if err := e.s.saveSnapshot(t.Context(), tenant, id, snap); err != nil {
		t.Fatal(err)
	}
	before := len(v.seen())
	if text, isErr := resultText(t, finalise("in_1").Result); !isErr || !strings.Contains(text, "somewhere else") || len(v.seen()) != before {
		t.Errorf("%s, %+v", text, v.seen()[before:])
	}
}

// Signed in at the app, its own server makes the call: KIFF is told that server, its tool and the one operation the grant pins,
// before the yes and as the tool is made. What's sent runs that operation, or nothing is sent.
//
// Refused: a pinned operation that was changed under its Card
func TestASignInsCallRunsWhatKIFFWasTold(t *testing.T) {
	e := newEnv(t)
	server, _ := callBase(e.vendor.MCPURL())
	want := kiff.VendorCall{Address: server, Tool: stripeWrite, Operation: "PostRefunds"}
	id, out := e.addToDetails(map[string]any{"tool": stripeWrite, "name": "refund_payment", "title": "Refund a payment", "amount_argument": "amount",
		"fixed_arguments": map[string]any{"stripe_api_operation_id": "PostRefunds"},
		"arguments":       map[string]any{"charge": arg("charge", "string"), "amount": arg("amount", "integer")}})
	e.approveAddition(id, out)
	if c, ok := e.kiff.Connection(tenant, "refund_payment"); !ok || c.Calls == nil || *c.Calls != want {
		t.Fatalf("told: %s, want %s", mustJSONString(c.Calls), mustJSONString(want))
	}
	if !slices.ContainsFunc(e.kiff.Asked, func(c kiff.ClassifyTool) bool { return c.Calls != nil && *c.Calls == want }) {
		t.Error("KIFF wasn't told it when it was asked what the tool is")
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"refund_payment": 5000}
	refund := func() (string, bool) {
		t.Helper()
		res, err := e.kiff.Call(t.Context(), "k_taf", "refund_payment", map[string]any{"charge": "ch_1", "amount": 300})
		if err != nil || res.Decision != "allowed" {
			t.Fatalf("%+v %v", res, err)
		}
		return resultText(t, res.Result)
	}
	if text, isErr := refund(); isErr {
		t.Fatal(text)
	}
	writes := func() int {
		calls, err := e.vendor.CallsSoFar(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return len(slices.DeleteFunc(calls, func(c fakes.VendorCall) bool { return c.Tool != stripeWrite }))
	}
	if n := writes(); n != 1 {
		t.Fatalf("sent %d", n)
	}
	// KIFF was told of a refund, and the connection now holds another operation.
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(g.Tools, func(t GrantedTool) bool { return t.Name == "refund_payment" })
	g.Tools[i].Fixed["stripe_api_operation_id"] = json.RawMessage(`"PostPayouts"`)
	if err := e.s.saveGrant(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	if text, isErr := refund(); !isErr || !strings.Contains(text, "something else than PostRefunds") || writes() != 1 {
		t.Errorf("sent %d: %s", writes(), text)
	}
	// What would be sent is held against what was said, by the server, the tool and the operation in it.
	for args, same := range map[string]bool{
		`{"stripe_api_operation_id":"PostRefunds","parameters":{}}`: true, `{"stripe_api_operation_id":"PostPayouts"}`: false,
		`{"stripe_api_operation_id":["PostRefunds"]}`: false, `{"parameters":{"stripe_api_operation_id":"PostRefunds"}}`: false, `[]`: false,
	} {
		if got := runsThere(&want, e.vendor.MCPURL(), stripeWrite, json.RawMessage(args)); got != same {
			t.Errorf("%s: %v", args, got)
		}
	}
	good := json.RawMessage(`{"stripe_api_operation_id":"PostRefunds"}`)
	if runsThere(&want, "https://mcp.other.example/mcp", stripeWrite, good) || runsThere(&want, e.vendor.MCPURL(), stripeRead, good) || runsThere(&want, e.vendor.MCPURL(), "create_refund", good) {
		t.Error("another server or tool is that call too")
	}
}

// A sign-in's call is said only where it's one: a server with an address of its own, and a broad tool narrowed to one operation.
func TestASignInsCallIsSaidWhereItsOne(t *testing.T) {
	pinned := func(tool, op string) GrantedTool {
		return GrantedTool{ToolRequest: ToolRequest{Tool: tool, Fixed: map[string]json.RawMessage{"stripe_api_operation_id": json.RawMessage(op)}}}
	}
	post := pinned(stripeWrite, `"PostCustomers"`)
	for name, c := range map[string]struct {
		req  Request
		tool GrantedTool
		want string
	}{
		"Stripe's":                     {Request{Server: "https://mcp.stripe.com"}, post, "mcp.stripe.com"},
		"with a slash":                 {Request{Server: "https://MCP.Stripe.com:443/"}, post, "mcp.stripe.com"},
		"with a path":                  {Request{Server: "https://mcp.stripe.com/mcp"}, post, "mcp.stripe.com/mcp"},
		"a query":                      {Request{Server: "https://mcp.stripe.com/mcp?mode=live"}, post, ""},
		"no operation pinned":          {Request{Server: "https://mcp.stripe.com"}, GrantedTool{ToolRequest: ToolRequest{Tool: stripeWrite}}, ""},
		"an operation that isn't one":  {Request{Server: "https://mcp.stripe.com"}, pinned(stripeWrite, `"Post Customers"`), ""},
		"a tool that does one thing":   {Request{Server: "https://mcp.stripe.com"}, pinned("create_refund", `"PostCustomers"`), ""},
		"a browser":                    {Request{Server: "https://mcp.stripe.com", Kind: KindBrowser}, post, ""},
		"a managed app":                {Request{Server: "https://mcp.stripe.com", Connector: &ConnectorRequest{}}, post, ""},
		"an API with a key of its own": {Request{Server: "https://mcp.stripe.com", API: &APIRequest{Base: "https://api.stripe.com"}}, post, ""},
	} {
		got := vendorCallOf(&Grant{Request: c.req}, c.tool.ToolRequest, "", "")
		if c.want == "" && got != nil || c.want != "" && (got == nil || *got != kiff.VendorCall{Address: c.want, Tool: stripeWrite, Operation: "PostCustomers"}) {
			t.Errorf("%s: %s", name, mustJSONString(got))
		}
	}
}
