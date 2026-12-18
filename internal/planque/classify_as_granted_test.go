package planque

import (
	"context"
	"encoding/json"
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
	if len(props) != 1 || props["id"] == nil || s["additionalProperties"] != false {
		t.Errorf("the narrowed charge read as KIFF classes it: %v, want {id} closed", s)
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
