package planque

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// The answer to setting tools names, for each managed app's tool that KIFF's reviewed row says is less with values its
// request leaves unmet, those values, the class and why, and the two ways to meet them, under the tool's name as set: a
// sheet's append asked with formulas allowed, and one narrowed with the setting named nowhere. One that fixes them as the
// row has them, one asked whole (KIFF sets them itself), one that leaves the setting to the taf, and a tool of a vendor's
// own server are named by nothing. Only the tools just set are named, by their definitions in the request, whether or not
// they're declared yet: on an addition, the ones set before aren't. It's a word in the answer, never a refusal: the tools
// stand as set.
func TestTheAnswerToSettingToolsNamesWhatMakesOneLess(t *testing.T) {
	appendRows := connector.Tool{Toolkit: "googlesheets", Slug: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND"}
	sheet := func(name string, fixed map[string]string, args ...string) ToolRequest {
		var f map[string]json.RawMessage
		for k, v := range fixed {
			if f == nil {
				f = map[string]json.RawMessage{}
			}
			f[k], _ = json.Marshal(v)
		}
		var a map[string]Argument
		for _, n := range args {
			if a == nil {
				a = map[string]Argument{}
			}
			a[n] = Argument{Path: n, Type: "string"}
		}
		return ToolRequest{Tool: appendRows.Alias(), Name: name, Fixed: f, Arguments: a}
	}
	set := []ToolRequest{
		sheet("add_quote_row", map[string]string{"insertDataOption": "INSERT_ROWS", "valueInputOption": "USER_ENTERED"}),
		sheet("add_plain_row", map[string]string{"insertDataOption": "INSERT_ROWS", "valueInputOption": "RAW"}),
		sheet("add_any_row", nil),
		sheet("add_row_the_taf_says", map[string]string{"insertDataOption": "INSERT_ROWS"}, "valueInputOption", "values"),
		sheet("add_row_named_nowhere", map[string]string{"insertDataOption": "INSERT_ROWS"}, "values"),
		{Tool: "create_refund", Name: "create_refund"},
	}
	// Set and not declared yet: the grant holds no tool of its own, only the request.
	g := &Grant{}
	g.Request.Tools = set
	g.Request.Connector = &ConnectorRequest{Toolkit: "googlesheets", Tools: []connector.Tool{appendRows}}
	if less := lessWhenFixed(&Grant{Request: Request{Tools: set}}, set); less != nil {
		t.Fatalf("a request with no app's definitions named %+v", less)
	}
	g.Connected = set[:3]
	if less := lessWhenFixed(g, justSet(g, true)); len(less) != 1 || less[0].Tool != "add_row_named_nowhere" {
		t.Fatalf("an addition named %+v, not its own tools alone", less)
	}
	if got := justSet(g, false); len(got) != len(set) {
		t.Fatalf("a first set named %d of its %d tools", len(got), len(set))
	}
	less := lessWhenFixed(g, set)
	if len(less) != 2 || less[0].Tool != "add_quote_row" || less[1].Tool != "add_row_named_nowhere" || less[0].Slug != "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND" ||
		less[0].Class != "write" || !slices.Equal(less[0].Unmet, []string{"valueInputOption"}) || !slices.Equal(less[1].Unmet, []string{"valueInputOption"}) || less[0].Ways != lessWays {
		t.Fatalf("named %+v", less)
	}
	b, err := json.Marshal(grantView{ID: "grt_1", LessWhenFixed: less})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.Contains(s, `"less_when_fixed":[{"tool":"add_quote_row","slug":"GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND","fixed":{`) || !strings.Contains(s, `"unmet":["valueInputOption"]`) ||
		!strings.Contains(s, `"valueInputOption":"RAW"`) || !strings.Contains(s, `"class":"write"`) {
		t.Fatalf("the answer: %s", s)
	}
	if b, _ := json.Marshal(grantView{ID: "grt_1"}); strings.Contains(string(b), "less_when_fixed") {
		t.Fatalf("a view that isn't the answer to setting tools: %s", b)
	}
}
