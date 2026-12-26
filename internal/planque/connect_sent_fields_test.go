package planque

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/profile"
)

// The agents connect tool's sent fields, per endpoint, as kiff/agents pins
// them (tool/planque/testdata/sent-fields.json, copied here as
// testdata/connect-sent-fields.json). The two files are kept byte for byte:
// when agents' list changes (its test's -update), the same file is copied
// here in the change that lands it, and this test reads the copy. Every field is posted to its endpoint,
// and planque's handler, which decodes strictly, must take each one: an
// "unknown field" answer means the tool sends what planque doesn't read.
// A handler may still refuse the body for another reason (a missing value, a
// grant in the wrong state); only an unknown field fails this.
func TestEveryFieldTheConnectToolSendsIsOnePlanqueTakes(t *testing.T) {
	raw, err := os.ReadFile("testdata/connect-sent-fields.json")
	if err != nil {
		t.Fatal(err)
	}
	var sent map[string][]string
	if err := json.Unmarshal(raw, &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent) < 4 {
		t.Fatalf("the list has %d endpoints", len(sent))
	}
	e := newEnv(t)
	g := e.connect()
	// A provider's app entry is answered in an account with its provider.
	ce, _ := newConnectorFixture(t)
	ats := make([]string, 0, len(sent))
	for at := range sent {
		ats = append(ats, at)
	}
	sort.Strings(ats)
	for _, at := range ats {
		method, path, _ := strings.Cut(at, " ")
		on := e
		if strings.Contains(path, "{connector}") {
			on = ce
		}
		path = strings.NewReplacer("{tenant}", tenant, "{id}", g.ID, "{entry}", StripeEntry, "{connector}", "connector:composio:desk_demo").Replace(path)
		body := bodyWith(sent[at])
		st, out := on.do(method, path, body, nil, "k_setup")
		if msg := fmt.Sprint(out["error"]); strings.Contains(msg, "unknown field") && !strings.HasPrefix(msg, "profile: ") {
			t.Errorf("%s: planque doesn't take a field the connect tool sends: %d %s", at, st, msg)
		}
		// And the handler is strict, so the check above means something: a
		// field it doesn't read is refused, by name, at the top and inside
		// every object the tool sends (a tools item, browser, api.auth…).
		for _, under := range objectPaths(sent[at]) {
			probe := bodyWith(sent[at])
			into(probe, under)["zz_not_planque"] = true
			if st, out := on.do(method, path, probe, nil, "k_setup"); !strings.Contains(fmt.Sprint(out["error"]), `unknown field "zz_not_planque"`) {
				t.Errorf("%s doesn't refuse a field it doesn't read under %q: %d %v", at, under, st, out["error"])
			}
		}
	}
}

// objectPaths are "" (the body) and every key path the list shows children
// under ("tools[]", "browser", "api.auth"), the objects a probe goes into. A
// free map (fixed_arguments, arguments, acts) has no children in the list, so
// it's never probed: its keys are the operation's or a site's.
func objectPaths(paths []string) []string {
	seen := map[string]bool{"": true}
	out := []string{""}
	for _, p := range paths {
		steps := strings.Split(p, ".")
		// A profile is its own document (kiff.profile.v1), parsed strictly by
		// profile.Parse once the request is taken; its own test pins that.
		if steps[0] == "profile" {
			continue
		}
		for i := 1; i < len(steps); i++ {
			parent := strings.Join(steps[:i], ".")
			if !seen[parent] {
				seen[parent] = true
				out = append(out, parent)
			}
		}
	}
	sort.Strings(out)
	return out
}

// into is the object at a key path of body ("tools[]" is its first item).
func into(body map[string]any, path string) map[string]any {
	obj := body
	if path == "" {
		return obj
	}
	for _, step := range strings.Split(path, ".") {
		key := strings.TrimSuffix(step, "[]")
		v := obj[key]
		if l, ok := v.([]any); ok && len(l) > 0 {
			v = l[0]
		}
		obj = v.(map[string]any)
	}
	return obj
}

// bodyWith is a JSON object holding every key path ("tools[].unit_lookup.path"),
// each leaf null (which any field decodes), each "[]" a one-item list.
func bodyWith(paths []string) map[string]any {
	root := map[string]any{}
	for _, p := range paths {
		put(root, strings.Split(p, "."))
	}
	return root
}

func put(obj map[string]any, steps []string) {
	key := steps[0]
	list := strings.HasSuffix(key, "[]")
	key = strings.TrimSuffix(key, "[]")
	if len(steps) == 1 {
		if _, ok := obj[key]; !ok {
			if list {
				obj[key] = []any{}
			} else {
				obj[key] = nil
			}
		}
		return
	}
	if list {
		items, _ := obj[key].([]any)
		if len(items) == 0 {
			items = []any{map[string]any{}}
		}
		item, _ := items[0].(map[string]any)
		if item == nil {
			item = map[string]any{}
			items[0] = item
		}
		put(item, steps[1:])
		obj[key] = items
		return
	}
	child, _ := obj[key].(map[string]any)
	if child == nil {
		child = map[string]any{}
	}
	put(child, steps[1:])
	obj[key] = child
}

// A profile the connect tool sends is its own document, parsed strictly: a
// valid profile with a field kiff.profile.v1 doesn't have is refused, by name.
func TestASentProfileIsParsedStrictly(t *testing.T) {
	valid := `{"v":"kiff.profile.v1","vendor":"Notion","transport":"mcp","pin":{"kind":"none"},"source":"drafted","test_proven":false,"operations":[{"tool":"read_page","title":"Read a page","kind":"read"}]}`
	if _, err := profile.Parse([]byte(valid)); err != nil {
		t.Fatalf("the valid profile: %v", err)
	}
	extra := strings.Replace(valid, `"vendor":"Notion"`, `"vendor":"Notion","zz_not_planque":true`, 1)
	if _, err := profile.Parse([]byte(extra)); err == nil || !strings.Contains(err.Error(), `unknown field "zz_not_planque"`) {
		t.Fatalf("a profile with an unknown field: %v", err)
	}
}

// A sent profile that could be read two ways ("v" twice, or "V" beside "v")
// is refused with the request, before profile.Parse reads it: the request's
// own decode checks every key at every depth.
func TestASentProfileReadTwoWaysIsRefused(t *testing.T) {
	e := newEnv(t)
	path := "/v1/accounts/" + tenant + "/grants/" + e.listedGrant() + "/tools"
	const twoWays = "the body must be one JSON object with the documented fields"
	tools := `"tools":[{"tool":"read_page","name":"read_page","title":"Read a page","read_only":true}]`
	for name, prof := range map[string]string{
		"v twice":        `{"v":"kiff.profile.v1","v":"kiff.profile.v0","vendor":"Notion","transport":"mcp","pin":{"kind":"none"},"source":"drafted","test_proven":false,"operations":[]}`,
		"V beside v":     `{"v":"kiff.profile.v1","V":"kiff.profile.v0","vendor":"Notion","transport":"mcp","pin":{"kind":"none"},"source":"drafted","test_proven":false,"operations":[]}`,
		"a nested twice": `{"v":"kiff.profile.v1","vendor":"Notion","transport":"mcp","pin":{"kind":"none","kind":"base_path"},"source":"drafted","test_proven":false,"operations":[]}`,
	} {
		st, out := e.do("POST", path, json.RawMessage(`{`+tools+`,"profile":`+prof+`}`), nil, "k_setup")
		if st != 400 || !strings.Contains(fmt.Sprint(out["error"]), twoWays) {
			t.Errorf("%s: %d %v, want 400 for a body read two ways", name, st, out["error"])
		}
	}
	// The same request with the profile written once isn't refused that way.
	plain := `{"v":"kiff.profile.v1","vendor":"Notion","transport":"mcp","pin":{"kind":"none"},"source":"drafted","test_proven":false,"operations":[]}`
	if _, out := e.do("POST", path, json.RawMessage(`{`+tools+`,"profile":`+plain+`}`), nil, "k_setup"); strings.Contains(fmt.Sprint(out["error"]), twoWays) {
		t.Errorf("a profile written once was refused as read two ways: %v", out["error"])
	}
}
