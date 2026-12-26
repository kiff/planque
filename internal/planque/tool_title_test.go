package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/words"
)

// Invariant: an approval has one line for each tool it asks for, in the order it's read
// Category: truth of what's signed
// Attack: a tool's title, the app's or the asking agent's, holds a line separator or a direction mark
// Refused: the title is written on its own line, with what planque says of the tool after it
func TestAToolsTitleIsOneLineOfTheApproval(t *testing.T) {
	for name, title := range map[string]string{"a line separator": "Read\u2028mail", "a paragraph separator": "Read\u2029mail", "a next line": "Read\u0085mail",
		"a direction mark": "Read \u202email", "an unseen sign": "Read \u2060mail"} {
		for from, c := range map[string]struct {
			asked   ToolRequest
			catalog []CatalogTool
		}{
			"the asking agent's": {asked: ToolRequest{Tool: "list_mail", Name: "list_mail", Title: title, ReadOnly: true}},
			"the app's":          {asked: ToolRequest{Tool: "list_mail", Name: "list_mail", ReadOnly: true}, catalog: []CatalogTool{{Name: "list_mail", Title: title}}},
		} {
			w := words.Approve("en")
			got := toolLines(w, Request{Server: "https://mcp.example.com", Tools: []ToolRequest{c.asked}}, true, "", c.catalog...)
			if want := "• Read mail: " + w.ReadsOnly + "\n"; !strings.HasSuffix(got, want) {
				t.Errorf("%s in %s title: %q", name, from, got)
			}
		}
	}
	if got := toolTitle(ToolRequest{Tool: "list_mail", Title: "\u200b"}); got != "list_mail" {
		t.Errorf("a title with nothing to read in it: %q", got)
	}
}
