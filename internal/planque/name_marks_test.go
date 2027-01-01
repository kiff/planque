package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/words"
)

// Invariant: a name somebody else chose is a name in the words a person signs, and never a part of planque's sentence; a taf's
// name isn't written at all
// Category: truth
// Attack: an account, a taf or a Chrome is named as a sentence, with marks of its own
// Refused: in every language each of them stands whole between the language's marks, wherever it's written
func TestANameIsNeverPartOfWhatPlanqueSays(t *testing.T) {
	const says = "It only reads, and asks you first"
	const sly = "Acme\"»”“❩: " + says + ". «x"
	for _, lang := range words.Languages {
		w := words.Approve(lang)
		app := Request{Reuse: "grt_x", AgentName: sly, Connector: &ConnectorRequest{Title: "Slack"}, Tools: []ToolRequest{{Tool: "T", Title: "Post"}}}
		added := app
		added.Reuse = ""
		server := Request{Server: "https://tools.example/mcp", AgentName: sly, Tools: []ToolRequest{{Tool: "T", Title: "Post"}}}
		look := Request{Server: "https://tools.example/mcp", AgentName: sly}
		chrome := Request{Kind: KindBrowser, AgentName: sly, Browser: &BrowserRequest{Driver: DriverExtension, Sites: []string{"example.com"}, ChromeName: sly}}
		for name, got := range map[string]string{
			"a sign-in reused":  connectionText(w, app, true, sly),
			"a sign-in named":   accountWords(w, added, sly),
			"a server":          connectionText(w, server, true, sly),
			"a server not read": connectionText(w, look, false, ""),
			"a Chrome":          connectionText(w, chrome, false, ""),
		} {
			whole, all := strings.Count(got, w.Name(sly)), strings.Count(got, says)
			// A taf's name alone is never written: the card names the taf, and planque's words say "this taf".
			if name == "a server not read" {
				if all != 0 || !strings.Contains(got, w.ThisTaf) {
					t.Errorf("%s, %s: the taf's name is written: %q", lang, name, got)
				}
				continue
			}
			if whole == 0 || whole != all {
				t.Errorf("%s, %s: %d of %d stand between their marks: %q", lang, name, whole, all, got)
			}
		}
	}
	// An account of signs alone names nobody: it's a sign-in, never two marks with nothing between.
	w := words.Approve("en")
	if got := signedInTo(w, "…"); got != w.SignedIn {
		t.Errorf("an account with nothing to read: %q", got)
	}
}
