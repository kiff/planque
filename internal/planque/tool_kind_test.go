package planque

import (
	"encoding/json"
	"github.com/kiff/planque/internal/jcs"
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

// A grant's tool kinds sit outside its signed request: a request signed before them, read and marshaled by this
// planque, gives the same canonical bytes the owner signed, and the grant's kinds are worked out from its catalog,
// never from anything the asking agent sends.
func TestAGrantSignedBeforeKindKeepsItsDigest(t *testing.T) {
	// As planque marshals a request: the same struct as before kinds, so the same bytes the owner signed.
	signed, err := json.Marshal(Request{Agent: "refunds", Server: "https://vendor.example.test/mcp", Tools: []ToolRequest{
		{Tool: "list_charges", Name: "list_charges_ab12", Title: "List charges", ReadOnly: true},
		{Tool: "create_refund", Name: "create_refund_ab12", Title: "Refund a charge", AmountArg: "amount", AmountUnit: "EUR"}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(signed), "kind") {
		t.Fatalf("a signed request carries a kind: %s", signed)
	}
	var q Request
	if err := json.Unmarshal(signed, &q); err != nil {
		t.Fatal(err)
	}
	got, err := digest(q)
	if err != nil {
		t.Fatal(err)
	}
	want, err := jcs.SHA256(signed)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		b, _ := json.Marshal(q)
		t.Fatalf("an earlier grant's digest moved: %s\nsigned %s\nnow    %s", got, signed, b)
	}
}

func TestAGrantsToolKindsComeFromItsCatalogOnly(t *testing.T) {
	g := &Grant{Request: Request{Tools: []ToolRequest{{Tool: "list_charges", Name: "list_charges_ab12"}, {Tool: "read_charge", Name: "read_charge_ab12"},
		{Tool: "stripe_api_read", Name: "stripe_api_read_ab12"}, {Tool: "not_listed", Name: "not_listed_ab12"}}},
		Catalog: []CatalogTool{
			{Name: "list_charges", ReadOnly: true, InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)},
			{Name: "read_charge", ReadOnly: true, InputSchema: json.RawMessage(`{"type":"object","properties":{"charge":{"type":"string"}},"required":["charge"]}`)},
			{Name: "stripe_api_read", ReadOnly: true, InputSchema: json.RawMessage(`{"type":"object","properties":{"parameters":{"type":"object"}}}`)},
		}}
	got := toolKinds(g)
	want := map[string]string{"list_charges_ab12": ToolKindList, "read_charge_ab12": ToolKindOne}
	if len(got) != len(want) || got["list_charges_ab12"] != ToolKindList || got["read_charge_ab12"] != ToolKindOne {
		t.Errorf("tool kinds: %v, want %v", got, want)
	}
	if b, _ := json.Marshal(g.Request); strings.Contains(string(b), "kind") {
		t.Errorf("the signed request carries a kind: %s", b)
	}
	v := grantView{Request: g.Request, ToolKinds: toolKinds(g)}
	if b, _ := json.Marshal(v); !strings.Contains(string(b), `"tool_kinds":{"list_charges_ab12":"list","read_charge_ab12":"one"}`) {
		t.Errorf("the grant listing's kinds: %s", b)
	}
	if toolKinds(&Grant{}) != nil {
		t.Error("a grant with no tools has kinds")
	}
}

// Bench 50601453292's task 06: the taf lists charges and reads one, the read being Stripe's generic read pinned to
// one charge. The generic tool's schema gives no kind, so the pinned read takes its kind from the arguments the
// request leaves the taf: one charge's id, so a read of one. A generic read pinned to nothing, or a pinned write,
// keeps none.
func TestAPinnedGenericReadTakesItsOperationsKind(t *testing.T) {
	generic := CatalogTool{Name: "stripe_api_read", ReadOnly: true, InputSchema: json.RawMessage(
		`{"type":"object","properties":{"stripe_api_operation_id":{"type":"string"},"parameters":{"type":"object"}},"required":["stripe_api_operation_id"]}`)}
	pinned := func(op string, args map[string]Argument) ToolRequest {
		return ToolRequest{Tool: "stripe_api_read", Name: "read_charge", Arguments: args,
			Fixed: map[string]json.RawMessage{"stripe_api_operation_id": json.RawMessage(`"` + op + `"`)}}
	}
	g := &Grant{Request: Request{Tools: []ToolRequest{
		{Tool: "list_charges", Name: "list_charges"},
		pinned("GetChargesCharge", map[string]Argument{"charge": {Path: "parameters.charge", Type: "string", Required: true}}),
	}}, Catalog: []CatalogTool{{Name: "list_charges", ReadOnly: true, InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)}, generic}}
	if got := toolKinds(g); got["list_charges"] != ToolKindList || got["read_charge"] != ToolKindOne {
		t.Fatalf("06's grant: %v, want list_charges list and read_charge one", got)
	}
	if k := pinnedKindOf(pinned("GetCharges", nil), generic); k != ToolKindList {
		t.Errorf("a pinned read with nothing required: %q, want list", k)
	}
	if k := pinnedKindOf(ToolRequest{Tool: "stripe_api_read"}, generic); k != "" {
		t.Errorf("a generic read pinned to nothing: %q, want none", k)
	}
	if k := pinnedKindOf(pinned("PostRefunds", map[string]Argument{"charge": {Type: "string", Required: true}}), CatalogTool{Name: "stripe_api_write"}); k != "" {
		t.Errorf("a pinned write: %q, want none here", k)
	}
}
