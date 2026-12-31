package connector

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// KIFF's reviewed row says what makes a tool less: a sheet's append, a delete by itself, is a plain write with its rows
// inserted and what's written stored as it is. A value is met where it's fixed at the row's value, or left for a call to
// name (KIFF sets it itself); it's unmet where it's fixed otherwise, or named nowhere, cut from the tool. A tool whose row
// names none, and one no row knows, name nothing.
func TestKIFFsRowSaysWhatMakesAToolLess(t *testing.T) {
	const app, appendRows = "googlesheets", "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND"
	raw := func(v string) json.RawMessage { b, _ := json.Marshal(v); return b }
	all := func(string) bool { return true }
	only := func(names ...string) func(string) bool {
		return func(n string) bool { return slices.Contains(names, n) }
	}
	for _, c := range []struct {
		name  string
		slug  string
		fixed map[string]json.RawMessage
		open  func(string) bool
		unmet []string
	}{
		{"asked whole", appendRows, nil, all, nil},
		{"one fixed, the other the taf's", appendRows, map[string]json.RawMessage{"insertDataOption": raw("INSERT_ROWS")}, only("valueInputOption"), nil},
		{"one fixed, the other named nowhere", appendRows, map[string]json.RawMessage{"insertDataOption": raw("INSERT_ROWS")}, only(), []string{"valueInputOption"}},
		{"both fixed as the row has them", appendRows, map[string]json.RawMessage{"insertDataOption": raw("INSERT_ROWS"), "valueInputOption": raw("RAW")}, only(), nil},
		{"both fixed, written otherwise", appendRows, map[string]json.RawMessage{"insertDataOption": json.RawMessage(` "INSERT_ROWS" `), "valueInputOption": raw("RAW")}, only(), nil},
		{"formulas allowed", appendRows, map[string]json.RawMessage{"insertDataOption": raw("INSERT_ROWS"), "valueInputOption": raw("USER_ENTERED")}, only(), []string{"valueInputOption"}},
		{"formulas allowed, though a call could name it", appendRows, map[string]json.RawMessage{"insertDataOption": raw("INSERT_ROWS"), "valueInputOption": raw("USER_ENTERED")}, all, []string{"valueInputOption"}},
		{"neither, named nowhere", appendRows, map[string]json.RawMessage{"range": raw("A1")}, only(), []string{"insertDataOption", "valueInputOption"}},
		{"a tool whose row names none", "GOOGLESHEETS_BATCH_GET", nil, only(), nil},
		{"a tool no row knows", "GOOGLESHEETS_NO_SUCH_TOOL", nil, only(), nil},
	} {
		w, unmet := KIFFLessWhen(app, c.slug, c.fixed, c.open)
		if !slices.Equal(unmet, c.unmet) {
			t.Errorf("%s: unmet %v, want %v", c.name, unmet, c.unmet)
			continue
		}
		if len(unmet) == 0 {
			continue
		}
		if string(w.Fixed["valueInputOption"]) != `"RAW"` || string(w.Fixed["insertDataOption"]) != `"INSERT_ROWS"` || w.Class != "write" || !strings.Contains(w.Why, "RAW") {
			t.Errorf("%s: %+v", c.name, w)
		}
	}
}
