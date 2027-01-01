package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// A narrowed tool is classed as the grant serves it (Setup Eval run 10): KIFF
// reads the arguments the grant names and nothing else, never the vendor's
// whole input. stripe_api_read pinned to GetChargesCharge with only its id at
// parameters.id is sent to KIFF as {id}, closed, which KIFF's reviewed row
// classes a read; the vendor's schema, whose free parameters could carry
// expand, made it money, so the refund job's charge read asked every call and
// Setup's own read was refused. A tool asked whole keeps the vendor's schema.
func TestANarrowedToolIsClassedAsTheGrantServesIt(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ctx := context.Background()
	vendor := json.RawMessage(`{"type":"object","properties":{"stripe_api_operation_id":{"type":"string"},"parameters":{"type":"object"},"stripe_context":{"type":"string"}},"required":["stripe_api_operation_id"]}`)
	listed := []mcpTool{{Name: "stripe_api_read", InputSchema: vendor, Annotations: json.RawMessage(`{"readOnlyHint":true}`)}}
	g := &Grant{Tenant: tenant, Request: Request{Server: stripeServer}, Audience: "https://relay.example/g1"}
	charge := ToolRequest{Tool: "stripe_api_read", Name: "get_charge", ReadOnly: true,
		Fixed:     map[string]json.RawMessage{stripeOperation: json.RawMessage(`"GetChargesCharge"`)},
		Arguments: map[string]Argument{"id": {Path: "parameters.id", Type: "string", Required: true}}}
	whole := ToolRequest{Tool: "stripe_api_read", Name: "stripe_api_read", ReadOnly: true}

	asked := func(t *testing.T, req ToolRequest) map[string]any {
		t.Helper()
		before := len(e.kiff.Asked)
		e.s.requestRead(ctx, g, req, listed)
		if len(e.kiff.Asked) != before+1 {
			t.Fatalf("KIFF asked %d times, want once", len(e.kiff.Asked)-before)
		}
		var schema map[string]any
		if err := json.Unmarshal(e.kiff.Asked[before].InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		return schema
	}
	s := asked(t, charge)
	props, _ := s["properties"].(map[string]any)
	// Its id, and its pinned operation named beside it as fixed: nothing else, closed.
	if len(props) != 2 || props["id"] == nil || props[stripeOperation] == nil || s["additionalProperties"] != false {
		t.Errorf("the narrowed charge read as KIFF classes it: %v, want {id, its pin} closed", s)
	}
	if got := e.kiff.Asked[len(e.kiff.Asked)-1]; got.Operation != "GetChargesCharge" || got.VendorTool != "stripe_api_read" {
		t.Errorf("the pin and the vendor's tool: %+v", got)
	}
	// Asked whole, the vendor's own schema, free parameters and all.
	s = asked(t, whole)
	props, _ = s["properties"].(map[string]any)
	if props["parameters"] == nil || s["additionalProperties"] != nil {
		t.Errorf("the whole tool as KIFF classes it: %v, want the vendor's schema", s)
	}
}

// What KIFF classes is what planque enforces: the narrowed charge read takes its id and nothing else, so an argument
// the grant doesn't name (expand, the vendor's free parameters) is refused at call time, before the vendor gets it.
func TestTheClassedSchemaIsWhatTheGrantEnforces(t *testing.T) {
	charge := ToolRequest{Tool: "stripe_api_read", Name: "get_charge", ReadOnly: true,
		Fixed:     map[string]json.RawMessage{stripeOperation: json.RawMessage(`"GetChargesCharge"`)},
		Arguments: map[string]Argument{"id": {Path: "parameters.id", Type: "string", Required: true}}}
	if _, err := charge.vendorArgs(map[string]any{"id": "ch_1"}); err != nil {
		t.Fatalf("the id: %v", err)
	}
	for name, args := range map[string]map[string]any{
		"expand":     {"id": "ch_1", "expand": []any{"customer"}},
		"parameters": {"id": "ch_1", "parameters": map[string]any{"expand": []any{"customer"}}},
	} {
		if _, err := charge.vendorArgs(args); err == nil {
			t.Errorf("%s: sent, though the grant names only id", name)
		}
	}
}

// A grant that fixes an argument a reviewed row holds is classed with it: stripe_api_read pinned to
// GetRefunds with parameters.expand fixed names expand to KIFF, so KIFF's row (a read, never with expand) doesn't hold
// and the tool stays money, though planque refuses the call anyway. A pin alone names only its operation.
func TestAFixedArgumentIsNamedToKIFF(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ctx := context.Background()
	vendor := json.RawMessage(`{"type":"object","properties":{"stripe_api_operation_id":{"type":"string"},"parameters":{"type":"object"}},"required":["stripe_api_operation_id"]}`)
	listed := []mcpTool{{Name: "stripe_api_read", InputSchema: vendor, Annotations: json.RawMessage(`{"readOnlyHint":true}`)}}
	g := &Grant{Tenant: tenant, Request: Request{Server: stripeServer}, Audience: "https://relay.example/g1"}
	names := func(req ToolRequest) string {
		before := len(e.kiff.Asked)
		e.s.requestRead(ctx, g, req, listed)
		return string(e.kiff.Asked[before].InputSchema)
	}
	expanded := ToolRequest{Tool: "stripe_api_read", Name: "list_refunds", ReadOnly: true,
		Fixed:     map[string]json.RawMessage{stripeOperation: json.RawMessage(`"GetRefunds"`), "parameters.expand": json.RawMessage(`["data.charge"]`)},
		Arguments: map[string]Argument{"limit": {Path: "parameters.limit", Type: "integer"}}}
	if got := names(expanded); !strings.Contains(got, `"expand"`) || !strings.Contains(got, `"limit"`) {
		t.Errorf("a fixed expand isn't named to KIFF: %s", got)
	}
	plain := expanded
	plain.Fixed = map[string]json.RawMessage{stripeOperation: json.RawMessage(`"GetRefunds"`)}
	if got := names(plain); strings.Contains(got, `"expand"`) || strings.Contains(got, `"parameters"`) {
		t.Errorf("a pin alone names more than its operation: %s", got)
	}
}

// A tool asked read-only and narrowed is classed at the ask as the connect will class it, so its person's yes never meets
// a refusal after it: a narrowed form KIFF answers as no read is refused at the ask; one it answers as a read passes; and
// where KIFF gives no answer the ask says nothing, and the connect, which always decides, still refuses what isn't a read.
// The whole tool and its narrowed form each get their own answer, in either order: a class is kept for what was classed.
// Category: authority
// Attack: a narrowed tool that isn't a read asked read-only, signed, and refused only once the person has said yes
// Refused: at the ask, before any card, where KIFF says so; never sooner than KIFF's own answer
func TestANarrowedReadIsClassedAtTheAskAsTheConnectWillClassIt(t *testing.T) {
	ctx := context.Background()
	vendor := json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"},"sql":{"type":"string"}}}`)
	listed := []mcpTool{{Name: "search_records", InputSchema: vendor, Annotations: json.RawMessage(`{"readOnlyHint":true}`)}}
	g := &Grant{Tenant: tenant, Request: Request{Server: "https://records.example/mcp"}, Audience: "https://relay.example/g1"}
	narrowed := func(arg string) ToolRequest {
		return ToolRequest{Tool: "search_records", Name: "search_" + arg, ReadOnly: true, Arguments: map[string]Argument{arg: {Path: arg, Type: "string"}}}
	}
	whole := ToolRequest{Tool: "search_records", Name: "search_records", ReadOnly: true}

	e := newEnv(t)
	e.enrol()
	if r := e.s.narrowedReadsRefused(ctx, g, []ToolRequest{narrowed("q")}, listed); r != nil {
		t.Fatalf("a narrowed read refused at the ask: %+v", r)
	}
	r := e.s.narrowedReadsRefused(ctx, g, []ToolRequest{narrowed("sql")}, listed)
	if r == nil || !strings.Contains(mustJSONString(r), "read_only") {
		t.Fatalf("a narrowed form KIFF answers as no read passed the ask: %+v", r)
	}
	// The whole tool, a write by its vendor's sql, and its narrowed read, each answered for itself, in either order.
	for _, order := range [][]ToolRequest{{whole, narrowed("q")}, {narrowed("q"), whole}} {
		f := newEnv(t)
		f.enrol()
		got := map[string]bool{}
		for _, req := range order {
			read, answered := f.s.requestClass(ctx, g, req, listed)
			if !answered {
				t.Fatalf("%s: no answer", req.Name)
			}
			got[req.Name] = read
		}
		if got["search_records"] || !got["search_q"] {
			t.Fatalf("each form's own class, in the order %s, %s: %v", order[0].Name, order[1].Name, got)
		}
	}
	// KIFF gives no answer: the ask says nothing, and the connect, when KIFF answers, refuses what isn't a read.
	d := newEnv(t)
	d.enrol()
	d.kiff.ClassifyDown = true
	if r := d.s.narrowedReadsRefused(ctx, g, []ToolRequest{narrowed("sql")}, listed); r != nil {
		t.Fatalf("refused at the ask on no answer: %+v", r)
	}
	d.kiff.ClassifyDown = false
	if d.s.requestRead(ctx, g, narrowed("sql"), listed) {
		t.Fatal("the connect took a narrowed form KIFF answers as no read")
	}
	// A tool the listing doesn't have is left to the connect too.
	other := narrowed("sql")
	other.Tool = "not_listed"
	if r := e.s.narrowedReadsRefused(ctx, g, []ToolRequest{other}, listed); r != nil {
		t.Fatalf("a tool the listing doesn't have refused at the ask: %+v", r)
	}
}

// The ask's own door: a narrowed read added to a connection its taf already has is refused at the ask, before anything
// is pending, where KIFF classes the narrowed form as no read though the whole tool is one; described as what it is, the
// same narrowed read goes on.
func TestANarrowedReadAddedToAConnectionIsClassedAtTheAsk(t *testing.T) {
	e := newEnv(t)
	e.vendor.ChangeTools = func(tools []map[string]any) []map[string]any {
		return append(tools, map[string]any{"name": "search_records", "description": "Search records",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
			"annotations": map[string]any{"readOnlyHint": true}})
	}
	id := e.connectedRefunds()
	acct := "/v1/accounts/" + tenant + "/grants/" + id
	ask := func(words string) (int, map[string]any) {
		return e.do("POST", acct+"/tools", map[string]any{"tools": []any{map[string]any{"tool": "search_records", "name": "search_records", "title": "Search records",
			"read_only": true, "arguments": map[string]any{"q": map[string]any{"path": "q", "type": "string", "description": words}}}}}, nil, "k_setup")
	}
	// Described so that KIFF classes the narrowed form a write, where the whole tool is a read.
	st, out := ask("mutation")
	if st != 400 || out["field"] != "read_only" {
		t.Fatalf("a narrowed form that isn't a read, at the ask: %d %v", st, out)
	}
	if g, _ := e.s.loadGrant(context.Background(), tenant, id); len(g.Pending) != 0 {
		t.Fatalf("a refused addition left something pending: %v", g.Pending)
	}
	if st, out := ask("words to look for"); st != 200 {
		t.Fatalf("a narrowed read, at the ask: %d %v", st, out)
	}
}
