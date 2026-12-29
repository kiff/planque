package planque

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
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

// Invariant: a managed app's tool narrowed to plain settings tells KIFF each of them, so KIFF reads the call by what the vendor
// will do (a row inserted, not cells written over), and nothing else changes for a tool granted before
// Category: authority
// Attack: a careful connection, its settings fixed out of the model's reach, reads worse on the Card than a loose one (a row
// added held as a delete); or a setting told to KIFF that the relay then doesn't hold to its one value
// Refused: only top-level text settings are told, each at the value the grant pins; a tool granted before tells what it told
func TestANarrowedToolTellsKIFFTheSettingsItFixes(t *testing.T) {
	const appendRow = `{"type":"object","properties":{"spreadsheet_id":{"type":"string"},"values":{"type":"array"},"insertDataOption":{"type":"string"},"valueInputOption":{"type":"string"},"range":{"type":"object","properties":{"sheet":{"type":"string"}}}}}`
	managed := Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: "googlesheets"}}
	settings := map[string]json.RawMessage{"insertDataOption": json.RawMessage(`"INSERT_ROWS"`), "valueInputOption": json.RawMessage(`"RAW"`)}
	req := ToolRequest{Tool: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND", Name: "add_row",
		Arguments: map[string]Argument{"spreadsheet_id": {Path: "spreadsheet_id", Type: "string"}, "values": {Path: "values", Type: "array"}}, Fixed: settings}
	if got := plainSettings(req); len(got) != 2 || got[0] != "insertDataOption" || got[1] != "valueInputOption" {
		t.Fatalf("settings %v", got)
	}
	told := GrantedTool{ToolRequest: req, InputSchema: json.RawMessage(appendRow), Settings: plainSettings(req)}
	if !sendsAsNamed(&Grant{Request: managed}, told) {
		t.Error("a tool whose every fixed setting KIFF is told isn't read by its own arguments")
	}
	var fixed map[string]string
	if err := json.Unmarshal(kiffConnection(&Grant{Request: managed}, told, "", "googlesheets").FixedArgs, &fixed); err != nil || fixed["insertDataOption"] != "INSERT_ROWS" || fixed["valueInputOption"] != "RAW" {
		t.Errorf("KIFF is told %v (%v)", fixed, err)
	}
	if err := told.takeKIFFFixed(map[string]any{"insertDataOption": "OVERWRITE"}); err == nil {
		t.Error("KIFF's call at another value than the grant's was taken")
	}
	// Granted before, as its grant stands: the tool tells nothing more by itself, and its grant's next refresh gives it its
	// settings (TestAnOlderManagedToolIsToldTheSettingsItFixesInPlace).
	before := GrantedTool{ToolRequest: req, InputSchema: json.RawMessage(appendRow)}
	if sendsAsNamed(&Grant{Request: managed}, before) || kiffConnection(&Grant{Request: managed}, before, "", "googlesheets").FixedArgs != nil {
		t.Error("a tool granted before tells KIFF something new")
	}
	// A setting KIFF can't hold (inside another argument, or not text) stays planque's, and the tool is held for the worst.
	for name, pin := range map[string]map[string]json.RawMessage{
		"inside another": {"range.sheet": json.RawMessage(`"Quotes"`), "insertDataOption": json.RawMessage(`"INSERT_ROWS"`)},
		"a number":       {"insertDataOption": json.RawMessage(`"INSERT_ROWS"`), "valueInputOption": json.RawMessage(`2`)},
	} {
		r := req
		r.Fixed = pin
		g := GrantedTool{ToolRequest: r, InputSchema: json.RawMessage(appendRow), Settings: plainSettings(r)}
		if len(g.Settings) != 1 || sendsAsNamed(&Grant{Request: managed}, g) {
			t.Errorf("%s: told %v, read by its arguments %v", name, g.Settings, sendsAsNamed(&Grant{Request: managed}, g))
		}
	}
}

// A managed app's tool keeps its plain settings when it's granted, and a tool of an app's own server keeps none.
func TestAToolsSettingsAreKeptWhenItsGranted(t *testing.T) {
	const appendRow = `{"type":"object","properties":{"values":{"type":"array"},"insertDataOption":{"type":"string"}}}`
	d := connector.Tool{Slug: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND", Toolkit: "googlesheets", InputSchema: json.RawMessage(appendRow)}
	req := ToolRequest{Tool: d.Alias(), Name: "add_row", Arguments: map[string]Argument{"values": {Path: "values", Type: "array", Schema: json.RawMessage(`{"type":"array","items":{"type":"array","items":{"type":"string"}}}`)}},
		Fixed: map[string]json.RawMessage{"insertDataOption": json.RawMessage(`"INSERT_ROWS"`)}}
	listed := []mcpTool{{Name: d.Alias(), InputSchema: json.RawMessage(appendRow)}}
	managed := &Grant{Request: Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: "googlesheets", Tools: []connector.Tool{d}}, Tools: []ToolRequest{req}}}
	got, refused := granted(managed, req, listed, false)
	if refused != "" || len(got.Settings) != 1 || got.Settings[0] != "insertDataOption" {
		t.Fatalf("granted %v (%s)", got.Settings, refused)
	}
	own := &Grant{Request: Request{Server: "https://vendor.example", Tools: []ToolRequest{req}}}
	if got, refused := granted(own, req, listed, false); refused != "" || got.Settings != nil {
		t.Fatalf("an app's own server's tool keeps %v (%s)", got.Settings, refused)
	}
}

// Invariant: a setting a calendar's tool fixes at a yes or no is told to KIFF as one, typed boolean, beside its text settings; a call at the other value is refused; and a tool granted before learns it, keeping what it told
//
// Category: authority
// Attack: a booking with no guest held for the worst it could do, since one of its settings was a yes or no that KIFF wasn't told
// Refused: every top-level text or yes-or-no setting is told at its pinned value, and the relay holds it to that value
func TestAYesOrNoSettingIsToldToKIFF(t *testing.T) {
	const create = `{"type":"object","properties":{"calendar_id":{"type":"string"},"send_updates":{"type":"string"},"create_meeting_room":{"type":"boolean"},"summary":{"type":"string"},"start_datetime":{"type":"string"}}}`
	managed := Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: "googlecalendar"}}
	req := ToolRequest{Tool: "GOOGLECALENDAR_CREATE_EVENT", Name: "book",
		Arguments: map[string]Argument{"summary": {Path: "summary", Type: "string"}, "start_datetime": {Path: "start_datetime", Type: "string"}},
		Fixed:     map[string]json.RawMessage{"calendar_id": json.RawMessage(`"primary"`), "send_updates": json.RawMessage(`"none"`), "create_meeting_room": json.RawMessage(`false`)}}
	if got := plainSettings(req); len(got) != 3 || got[0] != "calendar_id" || got[1] != "create_meeting_room" || got[2] != "send_updates" {
		t.Fatalf("settings %v", got)
	}
	told := GrantedTool{ToolRequest: req, InputSchema: json.RawMessage(create), Settings: plainSettings(req)}
	g := &Grant{Request: managed, Tools: []GrantedTool{told}}
	if !sendsAsNamed(g, told) {
		t.Error("a tool whose every setting KIFF is told isn't read by its own arguments")
	}
	var fixed map[string]any
	if err := json.Unmarshal(kiffConnection(g, told, "", "googlecalendar").FixedArgs, &fixed); err != nil || fixed["create_meeting_room"] != false || fixed["calendar_id"] != "primary" || fixed["send_updates"] != "none" {
		t.Errorf("KIFF is told %v (%v)", fixed, err)
	}
	if err := told.takeKIFFFixed(map[string]any{"create_meeting_room": true}); err == nil {
		t.Error("a call at the other yes or no was taken")
	}
	if err := told.takeKIFFFixed(map[string]any{"create_meeting_room": false}); err != nil {
		t.Errorf("a call at the pinned no: %v", err)
	}
	// The relay's listing types each as it is, so KIFF reads a yes or no as one.
	s := &Server{}
	for _, tool := range s.relayTools(context.Background(), g) {
		var schema struct {
			Properties map[string]map[string]any `json:"properties"`
		}
		_ = json.Unmarshal(tool.InputSchema, &schema)
		if p := schema.Properties["create_meeting_room"]; p["type"] != "boolean" || p["const"] != false {
			t.Errorf("listed as %v", p)
		}
		if p := schema.Properties["calendar_id"]; p["type"] != "string" || p["const"] != "primary" {
			t.Errorf("calendar_id listed as %v", p)
		}
	}
	// Granted before, with its two text settings told: it learns the yes or no, keeping both.
	before := &Grant{Request: managed, Tools: []GrantedTool{{ToolRequest: req, InputSchema: json.RawMessage(create), Settings: []string{"calendar_id", "send_updates"}, Connector: &connector.Tool{Slug: req.Tool, Toolkit: "googlecalendar"}}}}
	if changed := before.keepSettings(); !changed["book"] || len(before.Tools[0].Settings) != 3 {
		t.Errorf("a tool granted before: %v, settings %v", changed, before.Tools[0].Settings)
	}
	if changed := before.keepSettings(); len(changed) != 0 {
		t.Errorf("told again: %v", changed)
	}
}
