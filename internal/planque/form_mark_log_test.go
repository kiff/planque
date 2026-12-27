package planque

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// A read page's form mark is logged as names alone: the method, the action's
// host, the enctype, each field's name and count, and how many of the five
// keys the mark carries. Never what a field holds, its label, or the
// action's path or query, and one line per distinct mark.
func TestAFormMarkIsLoggedAsNamesAlone(t *testing.T) {
	const page = "https://shop.example/find"
	e := newBrowserEnv(t)
	var logs logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	g := e.connect()
	mark := &browser.FormMark{Method: "get", Action: "https://shop.example/account-7731/search?ref=hidden-ref",
		Enctype: browser.FormURLEncoded, Fields: map[string]int{"q": 1, "cat": 1}, Search: true}
	e.b.Pages = map[string]browser.Page{page: {URL: page, Title: "Find",
		Fields:   []browser.Field{{Ref: "q", Label: "Look for a pen", Kind: "search", Value: "typed-words-4411", Form: mark}},
		Controls: []browser.Control{{Ref: "go", Label: "Find", Submits: true, Form: mark}}}}
	if _, sc := e.call(g, "browse_open", map[string]any{"url": page}); code(sc) != "" {
		t.Fatalf("browse_open: %v", sc)
	}
	var lines []string
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, `"msg":"browser form mark"`) {
			lines = append(lines, l)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("form mark lines: %d, want 1\n%s", len(lines), logs.String())
	}
	for _, want := range []string{`"method":"get"`, `"action_host":"shop.example"`, `"enctype":"` + browser.FormURLEncoded + `"`,
		`"fields":"\"cat\"×1 \"q\"×1"`, `"keys":5`} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("the line lacks %s: %s", want, lines[0])
		}
	}
	for _, never := range []string{"typed-words-4411", "Look for a pen", "account-7731", "hidden-ref"} {
		if strings.Contains(logs.String(), never) {
			t.Errorf("the log carries %q", never)
		}
	}
}
