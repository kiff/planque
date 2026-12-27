package profile

import (
	"os"
	"strings"
	"testing"
)

// Invariant: a profile says who a message reaches only of a send that reaches outside, and never nobody
func TestOnlyIsOfASendThatReachesOutside(t *testing.T) {
	raw, err := os.ReadFile("testdata/outlook-to-one.json")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"a draft":               {`"effect": "sends"`, `"effect": "none_until_approved"`},
		"one that stays inside": {`"outside": true`, `"outside": false`},
	} {
		changed := strings.Replace(string(raw), c[0], c[1], 1)
		if changed == string(raw) {
			t.Fatalf("%s: the vector doesn't say %s", name, c[0])
		}
		if _, err := Parse([]byte(changed)); err == nil || !strings.Contains(err.Error(), "resource.only") {
			t.Errorf("%s: %v", name, err)
		}
	}
	i, j := strings.Index(string(raw), `"only": [`), strings.Index(string(raw), "]")
	if _, err := Parse([]byte(string(raw)[:i] + `"only": []` + string(raw)[j+1:])); err == nil || !strings.Contains(err.Error(), "resource.only") {
		t.Errorf("nobody: %v", err)
	}
}
