package planque

import (
	"strings"
	"testing"
)

// A site the agent suggested for the job, rather than the owner named, is kept as such on the grant, so the owner's
// card can show it as the agent's suggestion before their yes; it's one of the sites, and nothing else.
func TestASuggestedSiteIsKeptAsOneOfTheSites(t *testing.T) {
	e := newBrowserEnv(t)
	st, out := e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example", "Track.Example"}, "suggested": []string{" Track.Example", "track.example"}}, "tools": []map[string]any{{"tool": "browse_open", "title": "Browse open", "read_only": true}, {"tool": "browse_read", "title": "Browse read", "read_only": true}}})
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	b := out["request"].(map[string]any)["browser"].(map[string]any)
	if s, _ := b["suggested"].([]any); len(s) != 1 || s[0] != "track.example" {
		t.Errorf("suggested: %v", b)
	}
	// The owner's words, which their device signs, say which site was suggested, and leave the one they named as it is.
	if text, _ := out["text"].(string); !strings.Contains(text, "shop.example, track.example (suggested for this job, not named by you)") {
		t.Errorf("the owner's words don't mark the suggested site:\n%s", text)
	}
	// One the owner named alone carries no mark.
	st, out = e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}}, "tools": []map[string]any{{"tool": "browse_open", "title": "Browse open", "read_only": true}}})
	if st != 201 {
		t.Fatalf("named: %d %v", st, out)
	}
	if b := out["request"].(map[string]any)["browser"].(map[string]any); b["suggested"] != nil || strings.Contains(out["text"].(string), "suggested") {
		t.Errorf("a named site is marked: %v", out)
	}
	// A suggestion is one owner's registrable domain, by the Public Suffix List and its private section: a host under
	// one is refused with the domain to suggest, and a person's own page on a shared host stands for itself alone.
	for _, c := range []struct{ site, want string }{
		{"www.track.example", `isn't a registrable domain: a suggested site is the domain its owner registered, here "track.example"`},
		{"track.example.co.uk", `here "example.co.uk"`},
		{"someone.github.io", ""},
	} {
		st, out = e.ask(map[string]any{"browser": map[string]any{"sites": []string{c.site}, "suggested": []string{c.site}}, "tools": []map[string]any{{"tool": "browse_open", "title": "Browse open", "read_only": true}}})
		if c.want == "" && st != 201 || c.want != "" && (st != 400 || !strings.Contains(out["error"].(string), c.want)) {
			t.Errorf("%s: %d %v, want %q", c.site, st, out, c.want)
		}
	}
	// A shared host isn't a site at all, suggested or named.
	if st, out = e.ask(map[string]any{"browser": map[string]any{"sites": []string{"github.io"}, "suggested": []string{"github.io"}}}); st != 400 || !strings.Contains(out["error"].(string), "shared domain") {
		t.Errorf("a shared host: %d %v", st, out)
	}
	// A suggested site that isn't among the sites is refused: it would stand on no card.
	st, out = e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}, "suggested": []string{"track.example"}}, "tools": []map[string]any{{"tool": "browse_open", "title": "Browse open", "read_only": true}}})
	if st != 400 || !strings.Contains(out["error"].(string), `"track.example" isn't among browser.sites`) {
		t.Errorf("not among the sites: %d %v", st, out)
	}
}
