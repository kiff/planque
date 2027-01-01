package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// A refusal is told by what reached whom. The site that refused this very call got its request, so the answer names the
// site as the one that refused, and says what it got: never "Nothing was sent", and never that planque refused. planque
// stopping a call for a site that refused an earlier one sends nothing, and says so.
func TestASitesRefusalSaysWhatItGot(t *testing.T) {
	site := RefusedSite{Site: "carrier.example", Why: browser.RefusedDenied}
	const address = "https://carrier.example/track?n=4411"
	text := func(res map[string]any) string {
		t.Helper()
		raw, _ := json.Marshal(res["content"])
		var content []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(raw, &content)
		var b strings.Builder
		for _, c := range content {
			b.WriteString(c.Text)
		}
		if b.Len() == 0 {
			t.Fatalf("no words in %v", res)
		}
		return b.String()
	}
	for _, c := range []struct {
		name string
		res  map[string]any
		says []string
		not  []string
		sent bool // the structured answer's mark that a caller reads for whether a step ran
	}{
		{"the site refused a look: it got the address, and it's handed back last", refusedBySite(site, true, false, address),
			[]string{"Refused by the site: carrier.example refused automated browsing", "The site got this page's address and nothing more.", "Nothing on this page was read."},
			[]string{"Nothing was sent", "Refused by planque"}, false},
		{"the site refused after steps ran", refusedBySite(site, true, true, address),
			[]string{"Refused by the site:", "The steps before it ran; nothing more did."},
			[]string{"Nothing was sent", "Refused by planque", address}, true},
		{"planque stopped it, for an earlier refusal: nothing was sent", refusedBySite(site, false, false, address),
			[]string{"Refused by planque: carrier.example refused automated browsing", "Nothing was sent."},
			[]string{"Refused by the site", "The site got"}, false},
	} {
		got := text(c.res)
		for _, s := range c.says {
			if !strings.Contains(got, s) {
				t.Errorf("%s: %q isn't said: %s", c.name, s, got)
			}
		}
		for _, s := range c.not {
			if strings.Contains(got, s) {
				t.Errorf("%s: %q is said: %s", c.name, s, got)
			}
		}
		if sc := c.res["structuredContent"].(map[string]any); sc["code"] != browser.CodeSiteRefused || sc["sent"] != c.sent {
			t.Errorf("%s: its code is %v and its sent %v, want sent %v", c.name, sc["code"], sc["sent"], c.sent)
		}
	}
	// The address a refused look hands back stays its last line, alone, after every word of the answer.
	if got := text(refusedBySite(site, true, false, address)); !strings.HasSuffix(strings.TrimSpace(got), address) {
		t.Errorf("the address isn't the last line: %s", got)
	}
}
