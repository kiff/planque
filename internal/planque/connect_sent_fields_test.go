package planque

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

// The agents connect tool's sent fields, per endpoint, as kiff/agents pins
// them (tool/planque/testdata/sent-fields.json, copied here as
// testdata/connect-sent-fields.json). Every field is posted to its endpoint,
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
		if msg := fmt.Sprint(out["error"]); strings.Contains(msg, "unknown field") {
			t.Errorf("%s: planque doesn't take a field the connect tool sends: %d %s", at, st, msg)
		}
		// And the handler is strict, so the check above means something: a
		// field it doesn't read is refused, by name.
		body["zz_not_planque"] = true
		if st, out := on.do(method, path, body, nil, "k_setup"); !strings.Contains(fmt.Sprint(out["error"]), `unknown field "zz_not_planque"`) {
			t.Errorf("%s doesn't refuse a field it doesn't read: %d %v", at, st, out["error"])
		}
	}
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
