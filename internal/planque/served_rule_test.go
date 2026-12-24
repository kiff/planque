package planque

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

// A grant listed before a change to what planque serves keeps the catalog it
// was listed with, a tool served since left out. A catalog read that finds an
// earlier rule lists the tools again with the grant's own sign-in, keeps the
// new catalog and answers it; the tools the owner approved don't change. A
// listing that fails is refused, never answered stale.
func TestACatalogKeptUnderAnEarlierRuleIsListedAgainOnItsNextRead(t *testing.T) {
	e := newEnv(t)
	id := e.listedGrant()
	ctx := context.Background()
	g, err := e.s.loadGrant(ctx, tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	all := len(g.Catalog)
	if all < 2 {
		t.Fatalf("the fake vendor lists %d tools", all)
	}
	approved := mustJSONString(g.Tools)
	// As kept under an earlier rule: a smaller list, and its stamp.
	g.Catalog, g.CatalogRule = g.Catalog[:1], "floor1:k4:asks"
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id+"/catalog", nil, nil, "k_setup")
	if st != 200 || len(out["tools"].([]any)) != all {
		t.Fatalf("a catalog under an earlier rule: %d %v", st, out)
	}
	g, err = e.s.loadGrant(ctx, tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Catalog) != all || g.CatalogRule != servedRule {
		t.Fatalf("kept %d tools under %q", len(g.Catalog), g.CatalogRule)
	}
	if mustJSONString(g.Tools) != approved {
		t.Fatalf("the approved tools changed: %s, were %s", mustJSONString(g.Tools), approved)
	}

	// The vendor can't be reached: refused, never the stale list.
	g.Catalog, g.CatalogRule = g.Catalog[:1], "floor1:k4:asks"
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	e.vendor.Close()
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id+"/catalog", nil, nil, "k_setup"); st != 503 || out["tools"] != nil {
		t.Fatalf("a re-listing that failed: %d %v", st, out)
	}
}

// staleGrant is a listed grant whose catalog was kept under an earlier rule, without one tool its server lists. It says
// which.
func staleGrant(t *testing.T, e *env) (*Grant, string) {
	t.Helper()
	g, err := e.s.loadGrant(context.Background(), tenant, e.listedGrant())
	if err != nil {
		t.Fatal(err)
	}
	left := "list_charges"
	i := slices.IndexFunc(g.Catalog, func(c CatalogTool) bool { return c.Name == left })
	if i < 0 {
		t.Fatalf("the fake vendor lists no %s", left)
	}
	g.Catalog, g.CatalogRule = slices.Delete(g.Catalog, i, i+1), "floor1:k4:asks"
	if err := e.s.saveGrant(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	return g, left
}

// Add-tools chooses from the catalog of the day too: a stale catalog is
// listed again before the tools asked for are checked against it.
func TestAddToolsChoosesFromTheCatalogOfTheDay(t *testing.T) {
	e := newEnv(t)
	g, left := staleGrant(t, e)
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/tools",
		map[string]any{"tools": []any{map[string]any{"tool": left, "title": "Another"}}}, nil, "k_setup")
	if st != 200 {
		t.Fatalf("a tool served since the grant was listed: %d %v", st, out)
	}
}

// A signed-out grant whose catalog is stale answers as a signed-out read
// would, never 503 "try again", which wouldn't help.
func TestAStaleCatalogOnASignedOutGrantSaysItsSignedOut(t *testing.T) {
	e := newEnv(t)
	g, _ := staleGrant(t, e)
	g.Reconnect = true
	if err := e.s.saveGrant(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/catalog", nil, nil, "k_setup"); st == 200 || st == 503 {
		t.Fatalf("a signed-out grant's stale catalog: %d %v", st, out)
	}
}

// Invariant: a bank's own approval is never served, whatever server names it
// Category: authority
// Attack: any server lists a tool that approves a request at a bank; it's shown to be picked, asked for, or was granted before
// Refused: it's in no list, asked for it's refused by name, and a call of it is never sent
func TestABanksApprovalIsNeverServed(t *testing.T) {
	e := newEnv(t)
	for _, tool := range []string{"approve_request", "decline_request"} {
		if got := served([]mcpTool{{Name: "list_clients"}, {Name: tool}}); len(got) != 1 || got[0].Name != "list_clients" {
			t.Errorf("%s listed: %v", tool, got)
		}
		if r := toolsCheck([]ToolRequest{{Tool: "list_clients"}, {Tool: tool}}, "tools"); r == nil || r.Code != refToolNotServed || r.Tool != tool {
			t.Errorf("%s asked for: %+v", tool, r)
		}
		if _, err := e.s.callServed(context.Background(), "https://mcp.vendor.example/mcp", "token", tool, json.RawMessage(`{}`)); !errors.Is(err, errNotServed) {
			t.Errorf("%s sent: %v", tool, err)
		}
		if e.s.servedTool(&Grant{Tenant: tenant}, GrantedTool{ToolRequest: ToolRequest{Tool: tool}}) {
			t.Errorf("%s granted before is still listed to KIFF", tool)
		}
	}
}
