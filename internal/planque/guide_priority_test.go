package planque

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// appsAsked is the fake catalog, noting each app a grant reads from it: a
// grant that takes the managed connector's path reads its app first.
type appsAsked struct {
	fakeCatalogProvider
	asked *[]string
}

func (p appsAsked) App(_ context.Context, slug string) (connector.App, error) {
	*p.asked = append(*p.asked, slug)
	return connector.App{}, errors.New("no such app here")
}

// An app planque has a reviewed entry for is served by that entry, before
// the managed connector's: the catalog lists it, the tool search finds it and
// a grant asks for it, never the managed app. Any other app the managed
// connector offers takes the generic path: listed, found and asked for as
// the managed app (its grant reads the app from the managed connector,
// which here has none to give). One rule, both ways, in all three places Coach and the
// app reach an app by.
func TestAReviewedEntryWinsAndAnyOtherAppTakesTheGenericPath(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	var asked []string
	e.s.Connectors = map[string]connector.Provider{"fake": appsAsked{asked: &asked}}
	base := "/v1/accounts/" + tenant + "/catalog"

	st, out := e.do("GET", base, nil, nil, "k_setup")
	if st != 200 {
		t.Fatalf("catalog: %d %v", st, out)
	}
	listed := map[string]bool{}
	for _, v := range out["entries"].([]any) {
		listed[v.(map[string]any)["entry"].(string)] = true
	}
	st, out = e.do("GET", base+"/tools?q=refund%20invoices%20list", nil, nil, "k_setup")
	if st != 200 {
		t.Fatalf("search: %d %v", st, out)
	}
	found := map[string]bool{}
	for _, v := range out["tools"].([]any) {
		found[v.(map[string]any)["entry"].(string)] = true
	}

	for _, c := range []struct {
		toolkit, reviewed string
	}{
		{stripeToolkit, StripeEntry},
		{qontoToolkit, QontoEntry},
		{"desk_demo", ""},
	} {
		managed := "connector:fake:" + c.toolkit
		asked = nil
		st, out := e.do("POST", base+"/"+managed+"/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup")
		if c.reviewed != "" {
			// The reviewed entry, and only it.
			if !listed[c.reviewed] || listed[managed] || found[managed] {
				t.Errorf("%s: listed %v, found %v", c.toolkit, listed, found)
			}
			if msg, _ := out["error"].(string); st != 409 || !strings.Contains(msg, "catalog entry "+c.reviewed) || len(asked) != 0 {
				t.Errorf("%s: the managed app asked: %d %v", c.toolkit, st, out)
			}
			continue
		}
		// No reviewed entry: the generic path.
		if !listed[managed] || !found[managed] {
			t.Errorf("%s: listed %v, found %v", c.toolkit, listed, found)
		}
		if st == 409 || len(asked) != 1 || asked[0] != c.toolkit {
			t.Errorf("%s: the managed app asked: %d %v, read %v", c.toolkit, st, out, asked)
		}
	}
}
