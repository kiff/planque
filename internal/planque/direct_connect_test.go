package planque

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/appcredentials"
)

// A connection made in Connected apps with no taf (direct) signs a Google
// app in only to read it, and Drive only to the files picked; when its
// sign-in has nothing read-only to ask for, it isn't made that way, never with
// the usual access instead. A taf's own connection is unchanged.
func TestADirectGoogleConnectionAsksOnlyToRead(t *testing.T) {
	const g = "https://www.googleapis.com/auth/"
	path := "/v1/accounts/" + tenant + "/catalog/connector:composio:desk_demo/grants"

	e, f := newConnectorFixture(t)
	f.managed, f.noRecommend = true, true
	f.ceiling = []string{g + "gmail.modify", g + "gmail.readonly", g + "drive", g + "drive.readonly", g + "drive.file", g + "contacts.readonly", g + "userinfo.email"}
	st, out := e.do("POST", path, map[string]any{"agent": "agt_coach", "direct": true}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("direct: %d %v", st, out)
	}
	gr, _ := e.s.loadGrant(context.Background(), tenant, out["grant"].(map[string]any)["id"].(string))
	c := gr.Request.Connector
	if c.UsualAccess || !slices.Equal(c.Scopes, []string{g + "drive.file", g + "gmail.readonly"}) || len(f.scopedMade) != 1 {
		t.Fatalf("direct sign-in: %+v, made %v", c, f.scopedMade)
	}
	for _, wide := range []string{"gmail.modify", "drive.readonly", g + "drive ", "contacts"} {
		if strings.Contains(f.scopedMade[0]+" ", wide) {
			t.Fatalf("the direct sign-in asks for %q: %v", wide, f.scopedMade)
		}
	}

	// Nothing read-only to ask for: refused, and no sign-in set up.
	e2, f2 := newConnectorFixture(t)
	f2.managed, f2.noRecommend = true, true
	f2.ceiling = []string{"https://mail.google.com/", g + "userinfo.email"}
	if st, out := e2.do("POST", path, map[string]any{"agent": "agt_coach", "direct": true}, nil, "k_setup"); st != 409 || !strings.Contains(out["error"].(string), "connects through a taf") || len(f2.scopedMade) != 0 {
		t.Fatalf("no read-only scope: %d %v (made %v)", st, out, f2.scopedMade)
	}

	// Direct takes no tools.
	if st, out := e2.do("POST", path, map[string]any{"agent": "agt_coach", "direct": true, "tools": []string{"DESK_DEMO_REPLY"}}, nil, "k_setup"); st != 400 {
		t.Fatalf("direct with tools: %d %v", st, out)
	}

	// The same app for a taf, with no tools named, keeps today's sign-in.
	e3, f3 := newConnectorFixture(t)
	f3.managed, f3.noRecommend = true, true
	f3.ceiling = f.ceiling
	st, out = e3.do("POST", path, map[string]any{"agent": "agt_taf", "agent_name": "Replies"}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("a taf's: %d %v", st, out)
	}
	g3, _ := e3.s.loadGrant(context.Background(), tenant, out["grant"].(map[string]any)["id"].(string))
	if c := g3.Request.Connector; !slices.Contains(c.Scopes, g+"gmail.modify") {
		t.Fatalf("a taf's sign-in narrowed as if direct: %+v", c)
	}
}

// A reviewed catalog entry connected directly, with no taf, asks for none of
// its tools and no setup read: nothing is callable on it until a taf's Card
// grants it. The same entry for a taf keeps every tool.
func TestADirectCatalogEntryAsksForNoneOfItsTools(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ctx := context.Background()
	e.s.Applications = shippedApps(t)
	credentials := &appcredentials.Sealed{KV: e.kv, Sealer: e.s.Sealer}
	if err := credentials.Put(ctx, "googlesheets", appcredentials.Credentials{ClientID: "demo-client", Secret: "demo-secret"}); err != nil {
		t.Fatal(err)
	}
	e.s.ApplicationCredentials = credentials
	raw, err := os.ReadFile("../../deploy/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	if e.s.CatalogEntries, err = DecodeCatalog(raw, e.s.Applications); err != nil {
		t.Fatal(err)
	}
	path := "/v1/accounts/" + tenant + "/catalog/googlesheets@1/grants"
	st, out := e.do("POST", path, map[string]any{"agent": "agt_coach", "direct": true}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("direct: %d %v", st, out)
	}
	g, _ := e.s.loadGrant(ctx, tenant, out["grant"].(map[string]any)["id"].(string))
	if len(g.Request.Tools) != 0 || slices.ContainsFunc(g.Request.Tools, func(t ToolRequest) bool { return t.SetupReads }) {
		t.Fatalf("a direct entry holds tools: %+v", g.Request.Tools)
	}
	for _, body := range []map[string]any{
		{"agent": "agt_coach", "direct": true, "tools": []string{"getSheet"}},
		{"agent": "agt_coach", "direct": true, "setup_reads": []string{"getSheet"}},
	} {
		if st, out := e.do("POST", path, body, nil, "k_setup"); st != 400 {
			t.Fatalf("direct with %v: %d %v", body, st, out)
		}
	}
	// For a taf, the entry keeps its tools.
	st, out = e.do("POST", path, map[string]any{"agent": "agt_taf"}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("a taf's: %d %v", st, out)
	}
	if g, _ := e.s.loadGrant(ctx, tenant, out["grant"].(map[string]any)["id"].(string)); len(g.Request.Tools) == 0 {
		t.Fatal("a taf's entry grant lost its tools")
	}
}
