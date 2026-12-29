package planque

import (
	"bytes"
	"encoding/json"
	"testing"
)

// Invariant: an argument the request names without a schema takes the vendor's own at its path, as planque served it, and a
// call is checked against that schema as the vendor wrote it: nested fields, alternatives, lists of types, untyped values
// Category: authority
// Attack: a field the vendor's schema doesn't name, an object where a plain value goes, or a value of no form it takes, set
// through an argument nobody wrote a schema for
// Refused: each such call, at its path; nothing that can't be read is let through
func TestAnArgumentTakesTheVendorsOwnSchema(t *testing.T) {
	// An app none of us tried: a record whose fields hold an address inside, and tags of text or numbers.
	record := json.RawMessage(`{"type":"object","properties":{"base_id":{"type":"string"},"fields":{"type":"object","title":"Fields","properties":{` +
		`"Name":{"type":"string"},"Address":{"type":"object","properties":{"city":{"type":"string"}},"additionalProperties":false},` +
		`"Tags":{"type":"array","minItems":1,"items":{"anyOf":[{"type":"string"},{"type":"number"}]}},"Note":{"type":["string","null"]}}}}}`)
	// A sheet's rows as its vendor wrote them: each cell one of five types, with annotations beside.
	rows := json.RawMessage(`{"type":"object","properties":{"values":{"type":"array","title":"Values","examples":[[["a",1]]],"human_parameter_name":"Values",` +
		`"items":{"type":"array","items":{"anyOf":[{"type":"string"},{"type":"integer"},{"type":"number"},{"type":"boolean"},{"type":"null"}]}}}}}`)
	// A field whose value says no type at all: only a plain value fits it.
	free := json.RawMessage(`{"type":"array","items":{}}`)
	listed := []CatalogTool{{Name: "AIRTABLE_CREATE_RECORD", InputSchema: record}, {Name: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND", InputSchema: rows}}
	tools := []ToolRequest{
		{Tool: "AIRTABLE_CREATE_RECORD", Name: "add_record", Arguments: map[string]Argument{"fields": {Path: "fields", Type: "object"}}},
		{Tool: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND", Name: "add_row", Arguments: map[string]Argument{"values": {Path: "values", Type: "array"}}},
	}
	if r := checkTools("agt_taf", tools); r == nil {
		t.Fatal("an argument with no schema and none taken was let through")
	}
	vendorShaped(tools, listed)
	if r := checkTools("agt_taf", tools); r != nil {
		t.Fatalf("the vendor's own schema refused: %s", r.Msg)
	}
	fields, values := tools[0].Arguments["fields"].Schema, tools[1].Arguments["values"].Schema
	for _, c := range []struct {
		schema json.RawMessage
		value  string
		ok     bool
	}{
		{fields, `{"Name":"Ana","Address":{"city":"Lyon"},"Tags":["roof",2],"Note":"call first"}`, true},
		{fields, `{"Address":{"zip":"69001"}}`, false},
		{fields, `{"Tags":[{"a":1}]}`, false},
		{fields, `{"Tags":[true]}`, false},
		{fields, `{"Note":3}`, false},
		{fields, `{"Owner":"me"}`, false},
		{values, `[["Ana",12,1.5,true]]`, true},
		{values, `[[{"formula":"=1"}]]`, false},
		{values, `[[["nested"]]]`, false},
		{free, `["a",1,false]`, true},
		{free, `[{"a":1}]`, false},
	} {
		dec := json.NewDecoder(bytes.NewReader([]byte(c.value)))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		if why := fits(v, c.schema, "x"); (why == "") != c.ok {
			t.Errorf("%s: %q, want fits %v", c.value, why, c.ok)
		}
	}
	// A schema of the request's own is still held to what planque checks, and a path the vendor doesn't hold takes nothing.
	own := []ToolRequest{{Tool: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND", Name: "add_row", Arguments: map[string]Argument{
		"values": {Path: "values", Type: "array", Schema: json.RawMessage(`{"type":"array","items":{"anyOf":[{"type":"string"}]}}`)},
		"other":  {Path: "nowhere", Type: "array"}}}}
	vendorShaped(own, listed)
	if own[0].Arguments["values"].vendors || len(own[0].Arguments["other"].Schema) > 0 || checkTools("agt_taf", own) == nil {
		t.Error("a hand-written schema or a path the vendor doesn't hold was taken as the vendor's")
	}
}
