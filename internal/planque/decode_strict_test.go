package planque

import (
	"encoding/json"
	"strings"
	"testing"
)

// A body Go's decoder would read some other way than it's written is refused:
// a key twice, a key twice but for case (Go keeps the last, in any case), at any
// depth, and anything after the value. A plain body still decodes.
func TestDecodeStrictRefusesABodyThatReadsTwoWays(t *testing.T) {
	type inner struct {
		Tool string `json:"tool"`
	}
	type body struct {
		Agent string  `json:"agent"`
		Tools []inner `json:"tools"`
	}
	for _, c := range []struct{ name, raw string }{
		{"a key twice", `{"agent":"a","agent":"b"}`},
		{"a key twice but for case", `{"agent":"a","Agent":"b"}`},
		{"twice but for a long s (U+017F), as Go folds it", "{\"tools\":[{\"tool\":\"x\"}],\"tool\u017f\":[{\"tool\":\"y\"}]}"},
		{"twice but for the Kelvin sign (U+212A), as Go folds it", "{\"agent\":\"a\",\"tools\":[{\"tool\":\"x\",\"k\":1,\"\u212a\":2}]}"},
		{"twice in a nested object", `{"agent":"a","tools":[{"tool":"x","TOOL":"y"}]}`},
		{"a second value after the first", `{"agent":"a"}{"agent":"b"}`},
		{"bytes after the value", `{"agent":"a"} x`},
	} {
		var v body
		err := decodeStrict([]byte(c.raw), &v)
		if err == nil || !strings.Contains(err.Error(), "each key written once") {
			t.Fatalf("%s: %v (%+v)", c.name, err, v)
		}
	}
	var v body
	if err := decodeStrict([]byte(" {\"agent\":\"a\",\"tools\":[{\"tool\":\"x\"},{\"tool\":\"y\"}]}\n"), &v); err != nil || v.Agent != "a" || len(v.Tools) != 2 {
		t.Fatalf("a plain body: %v %+v", err, v)
	}
	// A field it doesn't take is still named.
	if err := decodeStrict([]byte(`{"agent":"a","uses":"x"}`), &v); err == nil || !strings.Contains(err.Error(), `unknown field "uses"`) {
		t.Fatalf("an unknown field: %v", err)
	}
}

// On a route: a grant request whose agent is written twice but for case is
// refused before anything is read from it.
func TestARouteRefusesAKeyWrittenTwiceButForCase(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	e.manager()
	raw := json.RawMessage(`{"server":"` + e.vendor.MCPURL() + `","agent":"agt_taf","Agent":"agt_other","tools":[{"tool":"list_charges","title":"List charges","name":"list_charges","read_only":true}]}`)
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", raw, nil, "k_setup")
	if st != 400 || !strings.Contains(out["error"].(string), "each key written once") {
		t.Fatalf("%d %v", st, out)
	}
}
