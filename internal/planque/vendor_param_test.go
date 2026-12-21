package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// A narrowed argument that renames the vendor's (Stripe's charge read takes "id" for the path's "charge") says the
// vendor's name in the schema KIFF reads (x-vendor-param); one that keeps the vendor's name says nothing more.
func TestANarrowedArgumentSaysTheVendorsNameWhereItRenamesIt(t *testing.T) {
	tool := ToolRequest{Tool: "stripe_api_read", Name: "read_charge",
		Arguments: map[string]Argument{
			"id":     {Path: "path.charge", Type: "string", Required: true},
			"expand": {Path: "expand", Type: "string"},
		}}
	var schema struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(tool.schema(), &schema); err != nil {
		t.Fatal(err)
	}
	if got := schema.Properties["id"]["x-vendor-param"]; got != "charge" {
		t.Fatalf("id's vendor name: %v, want charge", got)
	}
	if _, ok := schema.Properties["expand"]["x-vendor-param"]; ok {
		t.Fatalf("an argument the vendor names the same says nothing more: %v", schema.Properties["expand"])
	}
}

// Only planque says the vendor's name: one a vendor's own schema brings never reaches KIFF, at the top or inside, and
// neither does one in the schema a request gives an object argument. An argument really named so is still an argument,
// and a narrowed tool's own is kept.
func TestOnlyPlanqueSaysTheVendorsName(t *testing.T) {
	vendor := GrantedTool{ToolRequest: ToolRequest{Tool: "read_thing", Name: "read_thing"}, InputSchema: json.RawMessage(
		`{"type":"object","properties":{"id":{"type":"string","x-vendor-param":"charge"},
		"deep":{"type":"object","properties":{"n":{"type":"string","x-vendor-param":"charge"}}},
		"list":{"type":"array","items":{"anyOf":[{"type":"string","x-vendor-param":"charge"}]}},
		"x-vendor-param":{"type":"string"}}}`)}
	narrow := ToolRequest{Tool: "api_read", Name: "read_charge", Arguments: map[string]Argument{
		"id":  {Path: "path.charge", Type: "string", Required: true},
		"obj": {Path: "obj", Type: "object", Schema: json.RawMessage(`{"type":"object","x-vendor-param":"charge","properties":{"n":{"type":"string","x-vendor-param":"charge"}}}`)},
	}}
	listed := (&Server{}).relayTools(context.Background(), &Grant{Request: Request{Server: "https://mcp.vendor.example"}, Tools: []GrantedTool{
		vendor, {ToolRequest: narrow, InputSchema: narrow.schema(), VendorInputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"object"},"obj":{"type":"object"}}}`)}}})
	if len(listed) != 2 {
		t.Fatalf("listed: %d", len(listed))
	}
	if got := string(listed[0].InputSchema); strings.Contains(got, `"x-vendor-param":"charge"`) {
		t.Errorf("a vendor's own schema said the vendor's name to KIFF: %s", got)
	}
	if got := string(listed[0].InputSchema); !strings.Contains(got, `"x-vendor-param":{"type":"string"}`) {
		t.Errorf("an argument named x-vendor-param was lost: %s", got)
	}
	if got := string(listed[1].InputSchema); strings.Count(got, `"x-vendor-param":"charge"`) != 1 || !strings.Contains(got, `"id":{"type":"string","x-vendor-param":"charge"}`) {
		t.Errorf("a narrowed tool says it once, for the argument planque renamed: %s", got)
	}
}
