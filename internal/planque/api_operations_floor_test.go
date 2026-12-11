package planque

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// describeNames is the operations describe lists for key on tenant, and its
// answer, with api.base set when base isn't empty.
func (e *env) describeNames(tenant, key, description, base, q string) ([]string, map[string]any) {
	e.t.Helper()
	api := map[string]any{"url": description, "auth": map[string]any{"in": "header", "name": "X-Sheets-Key"}}
	if base != "" {
		api["base"] = base
	}
	body := map[string]any{"api": api}
	if q != "" {
		body["q"] = q
	}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/api/operations", body, nil, key)
	if st != 200 {
		e.t.Fatalf("describe: %d %v", st, out)
	}
	var names []string
	for _, o := range out["operations"].([]any) {
		names = append(names, o.(map[string]any)["name"].(string))
	}
	slices.Sort(names)
	return names, out
}

// describe lists only what a request can name: an operation the money floor
// holds on the API's server is never listed, so Coach never asks for one and
// has it refused. The fake spreadsheet has rows for its two reads, for a named
// test account, so its two writes are held there and left out.
func TestDescribeListsNoOperationTheFloorHolds(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	v := evalAppsAt(t, e.vendor.Server.URL)
	// The live floor: K4 for every account, KIFF asking on none.
	e.s.KIFFDenyAll = false
	sheets := v.SheetsDescription()

	names, out := e.describeNames(tenant, "k_setup", sheets, "", "")
	if want := []string{"getSheet", "listRows"}; !slices.Equal(names, want) {
		t.Fatalf("listed %v, want %v", names, want)
	}
	if out["total"] != float64(2) || !strings.Contains(mustJSONString(out["held"]), "2 operations") {
		t.Fatalf("total %v, held %v", out["total"], out["held"])
	}
	if strings.Contains(mustJSONString(out), "updateRow") || strings.Contains(mustJSONString(out), "appendRow") {
		t.Fatalf("a held operation is named: %v", out)
	}
	// Words that name a held write find nothing to ask for.
	if names, _ := e.describeNames(tenant, "k_setup", sheets, "", "update a row"); slices.Contains(names, "updateRow") {
		t.Fatalf("found by words: %v", names)
	}
	// What's listed is exactly what a request on that server isn't refused.
	for _, n := range []string{"getSheet", "listRows", "appendRow", "updateRow"} {
		held := e.s.moneyFloor(tenant, v.SheetsURL(), ToolRequest{Tool: n}, nil, true) != ""
		if held == slices.Contains(names, n) {
			t.Fatalf("%s: listed %v, held %v", n, slices.Contains(names, n), held)
		}
	}

	// The base asked for is the server judged: the same description pointed at
	// another server has no rows there, so nothing is listed.
	if names, _ := e.describeNames(tenant, "k_setup", sheets, "https://elsewhere.example/sheets/v1", ""); len(names) != 0 {
		t.Fatalf("listed on a server with no rows: %v", names)
	}
	// Another account isn't a named test account: no rows, nothing listed.
	if names, _ := e.describeNames("tnt_other", "k_other", sheets, "", ""); len(names) != 0 {
		t.Fatalf("listed to another account: %v", names)
	}
}

// Where KIFF asks on each call of a tool with no reviewed row, nothing is held
// whatever it's fixed to, so describe lists every operation, as before.
func TestDescribeListsEveryOperationWhereKIFFAsks(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	v := evalAppsAt(t, e.vendor.Server.URL)
	names, out := e.describeNames(tenant, "k_setup", v.SheetsDescription(), "", "")
	if want := []string{"appendRow", "getSheet", "listRows", "updateRow"}; !slices.Equal(names, want) {
		t.Fatalf("listed %v, want %v", names, want)
	}
	if _, ok := out["held"]; ok || out["total"] != float64(4) {
		t.Fatalf("held %v, total %v (%v)", out["held"], out["total"], slices.Sorted(maps.Keys(out)))
	}
}
