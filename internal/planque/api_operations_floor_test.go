package planque

import (
	"maps"
	"slices"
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
