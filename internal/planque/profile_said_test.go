package planque

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/profile"
)

// shapeAsShown is the profile's shape as a refusal shows it, filled in for a reply to a ticket as its reader would.
func shapeAsShown(t *testing.T, said string) json.RawMessage {
	t.Helper()
	_, shape, ok := strings.Cut(said, "between < and >: ")
	shape, _, end := strings.Cut(shape, " with one operation for each tool: reply_ticket")
	if !ok || !end {
		t.Fatalf("no shape with this request's tools: %s", said)
	}
	for says, is := range map[string]string{
		"the tool's name, as it stands in this request's tools":     "reply_ticket",
		"what it does, in a few words, 1 to 80 characters":          "Reply to a ticket",
		"read, or write":                                            "write",
		"single, or batch":                                          "single",
		"the argument that carries its id or address; or give path": "ticket",
		"what it is, one word: thread, invoice":                     "ticket",
	} {
		shape = strings.ReplaceAll(shape, "<"+says+">", is)
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(shape), &p); err != nil {
		t.Fatalf("the shape isn't one to fill in: %v: %s", err, shape)
	}
	op := p["operations"].([]any)[0].(map[string]any)
	for field, v := range op {
		if s, _ := v.(string); strings.HasPrefix(s, "<") {
			delete(op, field)
		}
	}
	op["effect"] = profile.EffectSends
	op["resource"] = map[string]any{"arg": "ticket", "noun": "ticket", "outside": true}
	raw, _ := json.Marshal(p)
	return raw
}

// Tools asked for on a sign-in with no profile, or with one that was guessed at, are refused once with the shape it takes and
// each thing that's wrong with it. What's shown, filled in, is taken. Both hold for the first tools and for more of them.
func TestARequestWithNoProfileToReadIsToldItsShape(t *testing.T) {
	e, f := newConnectorFixture(t)
	id := listConnector(t, e, f)
	path := "/v1/accounts/" + tenant + "/grants/" + id
	st, catalog := e.do("GET", path+"/catalog", nil, nil, "k_setup")
	if st != 200 {
		t.Fatalf("catalog: %d %v", st, catalog)
	}
	alias := catalog["tools"].([]any)[0].(map[string]any)["name"].(string)
	tools := []ToolRequest{{Tool: alias, Title: "Reply ticket", Name: "reply_ticket"}}
	ask := func(profile any) (int, string) {
		t.Helper()
		body := map[string]any{"tools": tools}
		if profile != nil {
			body["profile"] = profile
		}
		st, out := e.do("POST", path+"/tools", body, nil, "k_setup")
		return st, fmt.Sprint(out["error"])
	}
	told := func(st int, said string, each ...string) {
		t.Helper()
		if st != 400 {
			t.Fatalf("%d %s", st, said)
		}
		for _, w := range append(each, `{"v":"kiff.profile.v1","vendor":"Support desk","transport":"rest","pin":{"kind":"none"},"source":"drafted"`, "between < and >: ") {
			if n := strings.Count(said, w); n != 1 {
				t.Errorf("%q is said %d times: %s", w, n, said)
			}
		}
	}
	st, said := ask(nil)
	told(st, said, "none was sent")
	st, guessed := ask(map[string]any{"schema": "1", "version": 2, "app": "desk", "operations": []any{map[string]any{"tool": "reply_ticket", "title": 7, "kind": "write"}}})
	told(st, guessed, `"schema"`, `"version"`, `"app"`, "title is a string", "effect is none_until_approved")
	if st, out := e.do("GET", path, nil, nil, "k_setup"); st != 200 || out["status"] != StatusListed {
		t.Errorf("a refused request moved the connection: %d %v", st, out["status"])
	}
	if st, out := ask(shapeAsShown(t, said)); st != 200 {
		t.Fatalf("what's shown isn't taken: %d %s", st, out)
	}
}

// A request for a key's tools says it too, beside what else is wrong with it, and leaves nothing behind.
func TestAKeysProfileThatCantBeReadIsToldItsShape(t *testing.T) {
	e, v := stripeShop(t)
	before := len(e.grantsKept())
	st, out := e.askAPIGrant(v, deposit(nil), map[string]any{"profile": map[string]any{"schema": "1", "app": "shop"}})
	said := fmt.Sprint(out["error"])
	if st != 400 {
		t.Fatalf("%d %s", st, said)
	}
	for _, w := range []string{`"schema"`, `"app"`, `"transport":"rest"`, "with one operation for each tool: "} {
		if n := strings.Count(said, w); n != 1 {
			t.Errorf("%q is said %d times: %s", w, n, said)
		}
	}
	if n := len(e.grantsKept()); n != before {
		t.Errorf("a refused request left %d connections", n-before)
	}
}

// More tools on a connection that works are refused the same way, with what its owner approved standing in the shape, and it
// goes on as it was.
func TestMoreToolsWithNoProfileAreToldItsShape(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	path := "/v1/accounts/" + tenant + "/grants/" + g.ID
	_, catalog := e.do("GET", path+"/catalog", nil, nil, "k_setup")
	alias := catalog["tools"].([]any)[0].(map[string]any)["name"].(string)
	more := []ToolRequest{{Tool: alias, Title: "Answer ticket", Name: "answer_ticket"}}
	for what, p := range map[string]any{"none": nil, "guessed": map[string]any{"schema": "1"}} {
		body := map[string]any{"tools": more, "profile": p}
		if p == nil {
			delete(body, "profile")
		}
		st, out := e.do("POST", path+"/tools", body, nil, "k_setup")
		said := fmt.Sprint(out["error"])
		if st != 400 || strings.Count(said, `"vendor":"Support desk"`) != 1 || !strings.Contains(said, "for each tool: answer_ticket. ") {
			t.Errorf("%s: %d %s", what, st, said)
		}
	}
	if now, err := e.s.loadGrant(t.Context(), tenant, g.ID); err != nil || now.Digest != g.Digest || len(now.Tools) != len(g.Tools) || !profileReady(now) {
		t.Errorf("a refused request changed the connection: %v", err)
	}
}
