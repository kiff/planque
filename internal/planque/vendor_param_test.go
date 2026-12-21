package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// served is the input schema the relay lists to KIFF for a tool, its properties by name.
func served(t *testing.T, tool GrantedTool) (string, map[string]map[string]any) {
	t.Helper()
	listed := (&Server{}).relayTools(context.Background(), &Grant{Request: Request{Server: "https://mcp.vendor.example"}, Tools: []GrantedTool{tool}})
	if len(listed) != 1 {
		t.Fatalf("listed: %d", len(listed))
	}
	var schema struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(listed[0].InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	return string(listed[0].InputSchema), schema.Properties
}

func narrowedTool(args map[string]Argument) GrantedTool {
	r := ToolRequest{Tool: "api_read", Name: "read_charge", Arguments: args}
	return GrantedTool{ToolRequest: r, InputSchema: r.schema(), VendorInputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"object"}}}`)}
}

// A narrowed argument that renames the vendor's says the vendor's name to KIFF: the parameter's own in a container of
// parameters, the whole path for a field inside a parameter, so two objects' ids are never one name; and nothing where
// the name is the vendor's already.
func TestANarrowedArgumentSaysTheVendorsNameWhereItRenamesIt(t *testing.T) {
	for _, c := range []struct{ name, path, want string }{
		{"id", "path.charge", "charge"},
		{"id", "parameters.charge", "charge"},
		{"id", "query.charge", "charge"},
		{"id", "body.charge", "charge"},
		{"id", "charge", "charge"},
		{"charge", "path.charge", ""},
		{"expand", "expand", ""},
		{"id", "charge.id", "charge.id"},
		{"id", "customer.id", "customer.id"},
		{"id", "body.charge.id", "charge.id"},
		{"charge", "metadata.charge", "metadata.charge"},
		{"path", "path", ""},
	} {
		raw, props := served(t, narrowedTool(map[string]Argument{c.name: {Path: c.path, Type: "string"}}))
		if got, _ := props[c.name]["x-vendor-param"].(string); got != c.want {
			t.Errorf("%s at %s: vendor name %q, want %q: %s", c.name, c.path, got, c.want, raw)
		}
	}
}

// Only planque says the vendor's name, and only from the grant's own paths: one a vendor's own schema brings never
// reaches KIFF, at the top or inside, nor one in a request's object schema, nor one in a narrowed schema stored before
// planque dropped them. An argument really named so is still an argument.
func TestOnlyPlanqueSaysTheVendorsName(t *testing.T) {
	const said = `"x-vendor-param":"charge"`
	vendor := json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","x-vendor-param":"charge"},
		"deep":{"type":"object","properties":{"n":{"type":"string","x-vendor-param":"charge"}}},
		"list":{"type":"array","items":{"anyOf":[{"type":"string","x-vendor-param":"charge"}]}},
		"x-vendor-param":{"type":"string"}},
		"dependentSchemas":{"default":{"x-vendor-param":"charge"},"x-vendor-param":{"type":"object"}}}`)
	raw, props := served(t, GrantedTool{ToolRequest: ToolRequest{Tool: "read_thing", Name: "read_thing"}, InputSchema: vendor})
	if strings.Contains(raw, said) {
		t.Errorf("a vendor's own schema said the vendor's name to KIFF: %s", raw)
	}
	if props["x-vendor-param"]["type"] != "string" || !strings.Contains(raw, `"x-vendor-param":{"type":"object"}`) {
		t.Errorf("an argument named x-vendor-param was lost: %s", raw)
	}

	args := map[string]Argument{
		"id":  {Path: "path.charge", Type: "string", Required: true},
		"obj": {Path: "obj", Type: "object", Schema: json.RawMessage(`{"type":"object","x-vendor-param":"charge","properties":{"n":{"type":"string","x-vendor-param":"charge"}}}`)},
	}
	tool := narrowedTool(args)
	if strings.Contains(string(tool.InputSchema), "x-vendor-param") {
		t.Errorf("a request's object schema kept one: %s", tool.InputSchema)
	}
	if raw, props = served(t, tool); strings.Count(raw, said) != 1 || props["id"]["x-vendor-param"] != "charge" {
		t.Errorf("a narrowed tool says it once, for the argument it renames: %s", raw)
	}
	// Stored at approval before this: the object's own, and a stale name for the renamed argument.
	tool.InputSchema = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","x-vendor-param":"account"},"obj":{"type":"object","x-vendor-param":"charge"}}}`)
	if raw, props = served(t, tool); strings.Count(raw, said) != 1 || props["id"]["x-vendor-param"] != "charge" || props["obj"]["x-vendor-param"] != nil {
		t.Errorf("a stored schema's own was served: %s", raw)
	}

	// KIFF's classing is asked over schemas without it too, and one that carries none is sent as it is.
	if got := string((&Server{}).mcpClassify(&Grant{}, mcpTool{Name: "read_thing", InputSchema: vendor}).InputSchema); strings.Contains(got, said) {
		t.Errorf("a server's tool classed with it: %s", got)
	}
	if got := string(classifyOf(connector.Tool{Slug: "read_thing", InputSchema: vendor}).InputSchema); strings.Contains(got, said) {
		t.Errorf("a provider's tool classed with it: %s", got)
	}
	plain := json.RawMessage(`{"type": "object",  "properties": {}}`)
	if got := withoutVendorParams(plain); string(got) != string(plain) {
		t.Errorf("a schema without it changed: %s", got)
	}
}
