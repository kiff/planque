package planque

import (
	"context"
	"encoding/json"
	"testing"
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
