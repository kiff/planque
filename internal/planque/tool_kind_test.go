package planque

import (
	"encoding/json"
	"github.com/kiff/planque/internal/openapi"
	"strings"
	"testing"
)

// A tool's kind comes from its structure, never its name: the fake apps' own tools, each rule once, and a tool
// whose name says "list" but whose structure reads one item, read as one.
func TestAToolsKindComesFromItsStructure(t *testing.T) {
	schema := func(s string) json.RawMessage { return json.RawMessage(s) }
	for _, c := range []struct {
		name string
		tool CatalogTool
		want string
	}{
		{"desk search", CatalogTool{Name: "searchTickets", Method: "GET", Path: "/tickets"}, ToolKindList},
		{"desk fetch", CatalogTool{Name: "fetchTicket", Method: "GET", Path: "/tickets/{ticket}"}, ToolKindOne},
		{"desk delete", CatalogTool{Name: "deleteTicket", Method: "DELETE", Path: "/tickets/{ticket}"}, ToolKindWrite},
		{"payments list", CatalogTool{Name: "list_charges", ReadOnly: true, InputSchema: schema(`{"type":"object","properties":{}}`)}, ToolKindList},
		{"payments read", CatalogTool{Name: "read_charge", ReadOnly: true,
			InputSchema: schema(`{"type":"object","properties":{"charge":{"type":"string"}},"required":["charge"]}`)}, ToolKindOne},
		{"a money lookup", CatalogTool{Name: "get_charge", MoneyLookup: true,
			InputSchema: schema(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`)}, ToolKindOne},
		{"payments refund", CatalogTool{Name: "create_refund",
			InputSchema: schema(`{"type":"object","properties":{"charge":{"type":"string"}},"required":["charge"]}`)}, ToolKindWrite},
		{"a generic read", CatalogTool{Name: "stripe_api_read", ReadOnly: true,
			InputSchema: schema(`{"type":"object","properties":{"stripe_api_operation_id":{"type":"string"},"parameters":{"type":"object"}},"required":["stripe_api_operation_id"]}`)}, ""},
		{"named list, reads one", CatalogTool{Name: "list_one_charge", ReadOnly: true,
			InputSchema: schema(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`)}, ToolKindOne},
		{"no schema", CatalogTool{Name: "lookup", ReadOnly: true}, ""},
	} {
		if got := toolKindOf(c.tool); got != c.want {
			t.Errorf("%s: kind %q, want %q", c.name, got, c.want)
		}
	}
	b, err := json.Marshal(CatalogTool{Name: "fetchTicket", Method: "GET", Path: "/tickets/{ticket}"})
	if err != nil || !strings.Contains(string(b), `"kind":"one"`) || !strings.Contains(string(b), `"name":"fetchTicket"`) {
		t.Errorf("a catalog tool's JSON: %s %v", b, err)
	}
	var back CatalogTool
	if err := json.Unmarshal(b, &back); err != nil || back.Name != "fetchTicket" || back.Path != "/tickets/{ticket}" {
		t.Errorf("read back: %+v %v", back, err)
	}
}

// A grant's requested tools carry planque's kind, never the asking agent's: an API-key grant's from its operations,
// whatever the request sent.
func TestARequestedToolsKindIsPlanquesNeverTheAgents(t *testing.T) {
	snap := &openapi.Snapshot{Operations: []openapi.Operation{
		{Name: "searchTickets", Method: "GET", Path: "/tickets"}, {Name: "fetchTicket", Method: "GET", Path: "/tickets/{ticket}"},
	}}
	tools := []ToolRequest{{Tool: "searchTickets", Kind: ToolKindOne}, {Tool: "fetchTicket", Kind: ToolKindList}, {Tool: "unknownOp", Kind: ToolKindList}}
	markKinds(snap, tools)
	if tools[0].Kind != ToolKindList || tools[1].Kind != ToolKindOne || tools[2].Kind != "" {
		t.Errorf("kinds: %q %q %q", tools[0].Kind, tools[1].Kind, tools[2].Kind)
	}
}
