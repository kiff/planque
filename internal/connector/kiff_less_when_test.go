package connector

import (
	"encoding/json"
	"strings"
	"testing"
)

// KIFF's reviewed row says what makes a tool less: a sheet's append, a delete by itself, is a plain write with its rows
// inserted and what's written stored as it is. Asked with formulas allowed, or with nothing fixed, the values are named;
// asked with both, nothing is; a tool whose row names none, and one no row knows, name nothing.
func TestKIFFsRowSaysWhatMakesAToolLess(t *testing.T) {
	const app, appendRows = "googlesheets", "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND"
	raw := func(v string) json.RawMessage { b, _ := json.Marshal(v); return b }
	for _, c := range []struct {
		name  string
		slug  string
		fixed map[string]json.RawMessage
		want  bool
	}{
		{"formulas allowed", appendRows, map[string]json.RawMessage{"insertDataOption": raw("INSERT_ROWS"), "valueInputOption": raw("USER_ENTERED")}, true},
		{"nothing fixed", appendRows, nil, true},
		{"both fixed", appendRows, map[string]json.RawMessage{"insertDataOption": raw("INSERT_ROWS"), "valueInputOption": raw("RAW")}, false},
		{"both fixed, written otherwise", appendRows, map[string]json.RawMessage{"insertDataOption": json.RawMessage(` "INSERT_ROWS" `), "valueInputOption": raw("RAW")}, false},
		{"a tool whose row names none", "GOOGLESHEETS_BATCH_GET", nil, false},
		{"a tool no row knows", "GOOGLESHEETS_NO_SUCH_TOOL", nil, false},
	} {
		w, ok := KIFFLessWhen(app, c.slug, c.fixed)
		if ok != c.want {
			t.Errorf("%s: %v %+v", c.name, ok, w)
			continue
		}
		if !ok {
			continue
		}
		if string(w.Fixed["valueInputOption"]) != `"RAW"` || string(w.Fixed["insertDataOption"]) != `"INSERT_ROWS"` || w.Class != "write" || !strings.Contains(w.Why, "RAW") {
			t.Errorf("%s: %+v", c.name, w)
		}
	}
}
