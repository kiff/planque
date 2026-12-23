package planque

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/profile"
)

// KIFF lets a call go by the arguments it names, so planque says a tool's arguments are its vendor's only where a call can't mean anything else: nothing renamed, nested, fixed out of sight, or set after the permit.
func TestAToolsArgumentsAreSaidToBeItsVendorsOnlyWhereTheyAre(t *testing.T) {
	const sheet = `{"type":"object","properties":{"title":{"type":"string"},"folder_id":{"type":"string"}}}`
	managed := Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: "googlesheets"}}
	str := func(path string) Argument { return Argument{Path: path, Type: "string"} }
	for name, c := range map[string]struct {
		request Request
		tool    ToolRequest
		schema  string
		want    bool
	}{
		"a tool as its vendor lists it":        {managed, ToolRequest{}, sheet, true},
		"fewer of its arguments":               {managed, ToolRequest{Arguments: map[string]Argument{"title": str("title")}}, sheet, true},
		"a folder called title":                {managed, ToolRequest{Arguments: map[string]Argument{"title": str("folder_id")}}, sheet, false},
		"an argument put inside another":       {managed, ToolRequest{Arguments: map[string]Argument{"title": str("properties.title")}}, sheet, false},
		"a folder fixed out of sight":          {managed, ToolRequest{Arguments: map[string]Argument{"title": str("title")}, Fixed: map[string]json.RawMessage{"folder_id": json.RawMessage(`"f"`)}}, sheet, false},
		"a vendor's name the model can't take": {managed, ToolRequest{}, `{"type":"object","properties":{"title[]":{"type":"string"}}}`, false},
		"a schema nobody could read":           {managed, ToolRequest{}, `[`, false},
		"an app's own server":                  {Request{Server: "https://vendor.example"}, ToolRequest{}, sheet, false},
	} {
		c.tool.Tool, c.tool.Name = "GOOGLESHEETS_CREATE_GOOGLE_SHEET1", "make_sheet"
		tool := GrantedTool{ToolRequest: c.tool, InputSchema: json.RawMessage(c.schema)}
		if got := sendsAsNamed(&Grant{Request: c.request}, tool); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
		if got := kiffConnection(&Grant{Request: c.request}, tool, "", "googlesheets").VendorArgs; got != c.want {
			t.Errorf("%s: registered as %v, want %v", name, got, c.want)
		}
	}
}

// A tool registered before planque said it is told again, once, and what KIFF keeps is what planque says now.
func TestAnOlderRegistrationLearnsWhoseArgumentsItsToolsTake(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.s.refreshRegistration(context.Background(), g)
	conns := e.kiff.Connections(tenant)
	if len(conns) == 0 {
		t.Fatal("no tool registered")
	}
	for _, c := range conns {
		for _, tool := range g.Tools {
			if tool.Name == c.Name && c.VendorArgs != sendsAsNamed(g, tool) {
				t.Errorf("%s: KIFF holds %v", c.Name, c.VendorArgs)
			}
		}
	}
}

// Where one argument is what KIFF holds a tool for, the catalog says which others it runs with. Asked for with those
// alone, the tool takes nothing else, so it can't be sent the one that asks.
func TestTheCatalogSaysWhatAToolRunsWith(t *testing.T) {
	e, f := newConnectorFixture(t)
	id := listConnector(t, e, f)
	path := "/v1/accounts/" + tenant + "/grants/" + id
	row := func() map[string]any {
		t.Helper()
		e.s.classes = classCache{}
		st, out := e.do("GET", path+"/catalog", nil, nil, "k_setup")
		if st != 200 || len(out["tools"].([]any)) == 0 {
			t.Fatalf("catalog: %d %v", st, out)
		}
		return out["tools"].([]any)[0].(map[string]any)
	}
	if with, has := row()["runs_with"]; has {
		t.Fatalf("KIFF said nothing of it, and the catalog says %v", with)
	}
	slug := row()["slug"].(string)
	e.kiff.Classes = map[string]kiff.ToolClass{slug: {Class: "irreversible", Floor: "irreversible", RunsWith: []string{"text"}}}
	said := row()
	if with, _ := said["runs_with"].([]any); len(with) != 1 || with[0] != "text" {
		t.Fatalf("runs with %v", said["runs_with"])
	}
	asked := ToolRequest{Tool: said["name"].(string), Name: "write_down", Title: "Write it down", Arguments: map[string]Argument{"text": {Path: "text", Type: "string"}}}
	p := profile.Profile{V: profile.Version, Vendor: "Support desk", Transport: "rest", Pin: profile.Pin{Kind: "none"}, Source: "drafted",
		Operations: []profile.Operation{{Tool: "write_down", Title: "Write it down", Kind: "write", Effect: profile.EffectSends, Shape: "single", RequiredArguments: []string{"text"}}}}
	if st, out := e.do("POST", path+"/tools", map[string]any{"tools": []ToolRequest{asked}, "profile": p}, nil, "k_setup"); st != 200 {
		t.Fatalf("asked for with that alone: %d %v", st, out)
	}
	g, _ := e.s.loadGrant(context.Background(), tenant, id)
	var takes struct {
		Properties map[string]any `json:"properties"`
		Additional *bool          `json:"additionalProperties"`
	}
	schema := g.Request.Tools[0].schemaOver(g.Request.Connector.Tools[0].InputSchema)
	if err := json.Unmarshal(schema, &takes); err != nil || takes.Properties["text"] == nil || takes.Properties["ticket"] != nil || takes.Additional == nil || *takes.Additional {
		t.Fatalf("the taf may send %s", schema)
	}
}
