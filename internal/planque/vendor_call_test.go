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
			got := vendorCallOf(g, tool)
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
				if got := vendorCallOf(other, tool); got != nil {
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
