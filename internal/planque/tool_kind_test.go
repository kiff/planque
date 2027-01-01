package planque

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/kiff"
)

// The search Coach runs before any sign-in, and the grant's own list after one, say each managed tool's class, floor and
// whether KIFF knows it, as KIFF's classing answered, and whether a call may ever run by itself only where KIFF says so:
// so a first card can ask what the Card will hold. Both lists say the same of a tool.
func TestBothListsSayKIFFsClassOfATool(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.search = true
	e.s.classes = classCache{}
	e.kiff.Classes = map[string]kiff.ToolClass{
		"DESK_DEMO_SEARCH": {Class: "read", Floor: "read", ByItself: "yes"},
		"DESK_DEMO_REPLY":  {Class: "write", Floor: "write", ByItself: "within_a_count"},
	}
	want := map[string]map[string]any{
		"DESK_DEMO_SEARCH": {"class": "read", "floor": "read", "by_itself": "yes"},
		"DESK_DEMO_REPLY":  {"class": "write", "floor": "write", "by_itself": "within_a_count"},
	}
	said := func(where string, tools []any, slugKey string) {
		t.Helper()
		seen := 0
		for _, x := range tools {
			m, _ := x.(map[string]any)
			w, ok := want[m[slugKey].(string)]
			if !ok {
				if m["class"] == nil || m["floor"] == nil || m["by_itself"] != nil {
					t.Errorf("%s: %v, KIFF's class without by_itself, which KIFF didn't say", where, m)
				}
				continue
			}
			seen++
			for k, v := range w {
				if m[k] != v {
					t.Errorf("%s: %s's %s is %v, want %v", where, m[slugKey], k, m[k], v)
				}
			}
			if _, ok := m["unknown"]; ok {
				t.Errorf("%s: %s said unknown, and KIFF knows it", where, m[slugKey])
			}
		}
		if seen == 0 {
			t.Fatalf("%s: none of the tools: %v", where, tools)
		}
	}
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?q=tickets", nil, nil, "k_setup")
	if st != http.StatusOK {
		t.Fatalf("search: %d %v", st, out)
	}
	tools, _ := out["tools"].([]any)
	said("the search, before any sign-in", tools, "slug")

	id := listConnector(t, e, f)
	st, out = e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id+"/catalog", nil, nil, "k_setup")
	if st != http.StatusOK {
		t.Fatalf("the grant's catalog: %d %v", st, out)
	}
	tools, _ = out["tools"].([]any)
	said("the grant's list, after the sign-in", tools, "slug")

	// A tool KIFF doesn't know is said so, with the class KIFF closes it at.
	e.s.classes = classCache{}
	e.kiff.Classes = map[string]kiff.ToolClass{"DESK_DEMO_REPLY": {Class: "irreversible", Unknown: true, Floor: "irreversible"}}
	_, out = e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?q=tickets", nil, nil, "k_setup")
	tools, _ = out["tools"].([]any)
	seen := false
	for _, x := range tools {
		if m, _ := x.(map[string]any); m["slug"] == "DESK_DEMO_REPLY" {
			seen = true
			if m["unknown"] != true || m["class"] != "irreversible" || m["read_only"] != false {
				t.Errorf("a tool KIFF doesn't know: %v", m)
			}
		}
	}
	if !seen {
		t.Fatalf("a tool KIFF doesn't know isn't found: %v", out)
	}
}

// A vendor's own server, listed after the sign-in, says KIFF's class of each of its tools too, as KIFF answered when it
// was listed: the class the Card will hold, never one of planque's. A tool that takes the operation says none.
func TestAVendorsOwnListSaysKIFFsClassOfATool(t *testing.T) {
	e := newEnv(t)
	id := e.listedGrant()
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil || len(g.Catalog) < 2 {
		t.Fatalf("the fake vendor's list: %v %v", err, g.Catalog)
	}
	// The first listed tool that takes no operation: a tool that does take one says no class (takesAnOperation).
	first := ""
	for _, c := range g.Catalog {
		if !takesAnOperation(c.InputSchema) {
			first = c.Name
			break
		}
	}
	if first == "" {
		t.Fatalf("the fake vendor lists no tool that takes no operation: %v", g.Catalog)
	}
	e.s.classes = classCache{}
	e.kiff.Classes = map[string]kiff.ToolClass{first: {Class: "money", Floor: "money", ByItself: "within_a_total"}}
	g.CatalogRule = "an earlier rule" // listed again on its next read
	if err := e.s.saveGrant(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id+"/catalog", nil, nil, "k_setup")
	if st != http.StatusOK {
		t.Fatalf("the grant's catalog: %d %v", st, out)
	}
	tools, _ := out["tools"].([]any)
	for _, x := range tools {
		m, _ := x.(map[string]any)
		schema, _ := json.Marshal(m["input_schema"])
		if op := takesAnOperation(schema); op != (m["class"] == nil && m["floor"] == nil) {
			t.Errorf("a tool listed with class %v, taking an operation %v: %v", m["class"], op, m)
		}
		if m["name"] == first && (m["class"] != "money" || m["floor"] != "money" || m["by_itself"] != "within_a_total") {
			t.Errorf("%s isn't as KIFF classed it: %v", first, m)
		}
	}
	if len(tools) != len(g.Catalog) {
		t.Fatalf("listed %d of %d", len(tools), len(g.Catalog))
	}
}

// Before a connection exists, a money tool's search answer says KIFF's by_itself as KIFF gave it and draws no "goes
// ahead" from it: within_a_total holds only once a connection names a call's amount and currency, and what a person
// signs is KIFF's own lines on the draft.
func TestASearchBeforeAConnectionNeverSaysAMoneyToolGoesAhead(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.search = true
	e.s.classes = classCache{}
	e.kiff.Classes = map[string]kiff.ToolClass{
		"DESK_DEMO_REPLY": {Class: "money", Floor: "money", ByItself: "within_a_total"},
	}
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?q=tickets", nil, nil, "k_setup")
	if st != http.StatusOK {
		t.Fatalf("search: %d %v", st, out)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), `"by_itself":"within_a_total"`) {
		t.Fatalf("the money tool's by_itself isn't as KIFF gave it: %s", raw)
	}
	for _, said := range []string{"goes ahead", "go ahead", "by itself", "without asking"} {
		if strings.Contains(strings.ToLower(string(raw)), said) {
			t.Errorf("a search before any connection says %q: %s", said, raw)
		}
	}
}

// A vendor's tool that takes the operation as an argument says no class in a list: its class is the operation's, chosen
// only when it's asked, and the class KIFF gives it with none says what no call of it will be. One that takes none says
// KIFF's class; both still say whether they're reads, as before. Each of the three names an operation is taken by counts.
func TestAToolThatTakesAnOperationSaysNoClassInAList(t *testing.T) {
	e := newEnv(t)
	id := e.listedGrant()
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{stripeOperation, "operation", "operation_id"} {
		e.s.classes = classCache{}
		e.kiff.Classes = map[string]kiff.ToolClass{
			"vendor_api_read": {Class: "irreversible", Floor: "read", Unknown: true, ByItself: "never"},
			"vendor_list":     {Class: "read", Floor: "read", ByItself: "yes"},
		}
		listed := []mcpTool{
			{Name: "vendor_api_read", InputSchema: json.RawMessage(`{"type":"object","properties":{"` + arg + `":{"type":"string"},"params":{"type":"object"}}}`)},
			{Name: "vendor_list", InputSchema: json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer"}}}`)},
		}
		c := e.s.mcpClasses(context.Background(), g, listed)
		if k, ok := c.kinds["vendor_api_read"]; ok || k != (ToolKind{}) {
			t.Errorf("%s: a tool that takes the operation says a class: %+v", arg, k)
		}
		if k := c.kinds["vendor_list"]; k != (ToolKind{Class: "read", Floor: "read", ByItself: "yes"}) {
			t.Errorf("%s: a tool that takes none says %+v; want KIFF's class", arg, k)
		}
		if _, ok := c.reads["vendor_api_read"]; !ok || !c.reads["vendor_list"] {
			t.Errorf("%s: reads %v; want both tools answered, the list a read", arg, c.reads)
		}
		cat := catalogOf(listed, c)
		raw, _ := json.Marshal(cat)
		if strings.Count(string(raw), `"class":`) != 1 {
			t.Errorf("%s: the catalog says %s; want a class on the tool that takes no operation alone", arg, raw)
		}
	}
}
