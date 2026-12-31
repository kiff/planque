package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// The answer to setting tools names, for each managed app's tool that KIFF's reviewed row says is less with values its
// request doesn't fix, those values, the class and why, under the tool's name as set: a sheet's append asked with formulas
// allowed. One that fixes them as the row has them, and a tool of a vendor's own server, are named by nothing. It's a word
// in the answer, never a refusal: the tools stand as set.
func TestTheAnswerToSettingToolsNamesWhatMakesOneLess(t *testing.T) {
	sheet := func(name string, fixed map[string]string) GrantedTool {
		f := map[string]json.RawMessage{}
		for k, v := range fixed {
			f[k], _ = json.Marshal(v)
		}
		return GrantedTool{ToolRequest: ToolRequest{Tool: "connector_x", Name: name, Fixed: f},
			Connector: &connector.Tool{Toolkit: "googlesheets", Slug: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND"}}
	}
	g := &Grant{Tools: []GrantedTool{
		sheet("add_quote_row", map[string]string{"insertDataOption": "INSERT_ROWS", "valueInputOption": "USER_ENTERED"}),
		sheet("add_plain_row", map[string]string{"insertDataOption": "INSERT_ROWS", "valueInputOption": "RAW"}),
		{ToolRequest: ToolRequest{Tool: "create_refund", Name: "create_refund"}},
	}}
	less := lessWhenFixed(g)
	if len(less) != 1 || less[0].Tool != "add_quote_row" || less[0].Slug != "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND" || less[0].Class != "write" {
		t.Fatalf("named %+v", less)
	}
	b, err := json.Marshal(grantView{ID: "grt_1", LessWhenFixed: less})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.Contains(s, `"less_when_fixed":[{"tool":"add_quote_row","slug":"GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND","fixed":{`) ||
		!strings.Contains(s, `"valueInputOption":"RAW"`) || !strings.Contains(s, `"class":"write"`) {
		t.Fatalf("the answer: %s", s)
	}
	if b, _ := json.Marshal(grantView{ID: "grt_1"}); strings.Contains(string(b), "less_when_fixed") {
		t.Fatalf("a view that isn't the answer to setting tools: %s", b)
	}
}
