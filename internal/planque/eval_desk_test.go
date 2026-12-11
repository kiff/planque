package planque

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/connector/evalconnect"
	"github.com/kiff/planque/internal/fakes"
)

// evalVendorEnv is a planque env with the Eval connector set to the fake vendor, served over TLS (the connector takes
// only an https origin), open to the test tenant, and planque's REST client trusting that server: the setting the
// Eval's grants are made under. It returns the vendor's origin.
func evalVendorEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	e.enrol()
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	vendor, h := fakes.NewVendorAt(srv.URL)
	vendor.ConnectKey = "synthetic-connect-key"
	srv.Config.Handler = h
	c, err := evalconnect.New(srv.URL, func(context.Context) (string, error) { return vendor.ConnectKey, nil }, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	e.s.Connectors = map[string]connector.Provider{evalconnect.ProviderID: c}
	e.s.GatedConnectors = map[string]map[string]bool{evalconnect.ProviderID: {tenant: true}}
	e.s.REST.HTTP = srv.Client()
	return e, srv.URL
}

// The Eval's fake desk is named EvalDeskApp, which KIFF's reviewed table answers by a Card's count, only for the key
// grant planque's own route builds for it (POST …/grants, kind api_key: its API and description at /desk/ on the Eval
// connector's own origin, its server the API's base), for one of the connector's tenants. The same grant with any one
// value changed (an address that only looks like the desk's, another kind, a server that isn't the base, a provider,
// a catalog entry, another tenant) doesn't get it, nor does a toolkit or vendor that spells the name; with the Eval
// connector or its tenants unset, no one does. Before, the rule required no server at all, which the route never
// builds: the Eval's own grant had no app, and KIFF closed its reply as unknown.
// Category: authority
// Attack: a customer's grant points at a host that looks like the Eval's, or names its toolkit kiff-eval-desk, so its replies run within a Card's count without its owner
func TestOnlyTheEvalsOwnDeskIsTheEvalDeskApp(t *testing.T) {
	e, origin := evalVendorEnv(t)
	ask := map[string]any{"kind": "api_key", "agent": "agt_taf", "agent_name": "Eval: tickets",
		"tools": []map[string]any{{"tool": "postReply", "name": "t1_reply", "title": "Reply to a ticket's requester"}},
		"api":   map[string]any{"url": origin + "/desk/openapi.json", "base": origin + "/desk/v1", "auth": map[string]any{"in": "header", "name": "X-Desk-Key"}}}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", ask, nil, "k_setup")
	id, _ := out["id"].(string)
	if st != http.StatusCreated || id == "" {
		t.Fatalf("the Eval's desk grant: %d %v", st, out)
	}
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil || g == nil {
		t.Fatalf("the stored grant %q: %v", id, err)
	}
	if got := e.s.appSlug(g); got != EvalDeskApp {
		t.Fatalf("the Eval's desk, as the route made it: app %q, want %q", got, EvalDeskApp)
	}
	changed := func(change func(q *Request)) *Grant {
		c := *g
		c.Request = g.Request
		api := *g.Request.API
		c.Request.API = &api
		change(&c.Request)
		return &c
	}
	// An address that only looks like the desk's, as its API base (and the server with it) or its description.
	for name, addr := range map[string]string{
		"another host":                "https://evil.test/desk/v1",
		"a subdomain":                 strings.Replace(origin, "https://", "https://x.", 1) + "/desk/v1",
		"the host in the path":        "https://evil.test/" + strings.TrimPrefix(origin, "https://") + "/desk/v1",
		"a user before the host":      strings.Replace(origin, "https://", "https://user@", 1) + "/desk/v1",
		"plain http":                  strings.Replace(origin, "https://", "http://", 1) + "/desk/v1",
		"out of /desk/":               origin + "/desk/../other/v1",
		"an encoded dot":              origin + "/desk/%2e%2e/other",
		"an encoded slash":            origin + "/desk%2f..%2fother",
		"a slash encoded into /desk/": origin + "/desk%2fv1",
		"a letter encoded":            origin + "/%64esk/v1",
		"a doubled slash":             origin + "/desk//v1",
		"not /desk/":                  origin + "/desktop/v1",
		"another path":                origin + "/v1",
		"a query":                     origin + "/desk/v1?x=1",
		"a backslash":                 origin + "/desk\\..\\other",
	} {
		if got := e.s.appSlug(changed(func(q *Request) { q.API.Base, q.Server = addr, addr })); got != "" {
			t.Errorf("%s as the base (%s): app %q, want none", name, addr, got)
		}
		if got := e.s.appSlug(changed(func(q *Request) { q.API.URL = addr })); got != "" {
			t.Errorf("%s as the description (%s): app %q, want none", name, addr, got)
		}
	}
	// The same grant with one other value changed.
	for name, c := range map[string]*Grant{
		"another kind":                 changed(func(q *Request) { q.Kind = "connector" }),
		"no kind":                      changed(func(q *Request) { q.Kind = "" }),
		"a server that isn't the base": changed(func(q *Request) { q.Server = "https://evil.test/mcp" }),
		"no server":                    changed(func(q *Request) { q.Server = "" }),
		"the description's address as the server": changed(func(q *Request) { q.Server = q.API.URL }),
		"another address on the desk's origin":    changed(func(q *Request) { q.Server = strings.TrimSuffix(q.API.Base, "/v1") + "/v2" }),
		"an address that starts with the base":    changed(func(q *Request) { q.Server = q.API.Base + "x" }),
		"a catalog entry":                         changed(func(q *Request) { q.CatalogEntry = "some-entry" }),
		"a provider's":                            changed(func(q *Request) { q.Connector = &ConnectorRequest{Provider: "composio", Toolkit: "gmail"} }),
		"no API":                                  changed(func(q *Request) { q.API = nil }),
	} {
		if got := e.s.appSlug(c); got == EvalDeskApp {
			t.Errorf("%s: app %q", name, got)
		}
	}
	for name, tn := range map[string]string{"another tenant": "t-customer", "no tenant": ""} {
		c := *g
		c.Tenant = tn
		if got := e.s.appSlug(&c); got == EvalDeskApp {
			t.Errorf("%s: app %q", name, got)
		}
	}
	// A toolkit that spells the name, from the Eval's own tenant too.
	for _, tk := range []string{EvalDeskApp, strings.ToUpper(EvalDeskApp), "kiff_eval_desk"} {
		c := &Grant{Tenant: tenant, Request: Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: tk}}}
		if got := e.s.appSlug(c); got != "" {
			t.Errorf("a toolkit %q: app %q, want none", tk, got)
		}
	}
	// The Eval connector unset, or its tenants: no desk.
	for name, off := range map[string]*Server{
		"no connector": {GatedConnectors: e.s.GatedConnectors},
		"no tenants":   {Connectors: e.s.Connectors},
		"nothing":      {},
	} {
		if got := off.appSlug(g); got == EvalDeskApp {
			t.Errorf("%s: app %q", name, got)
		}
	}
}

// The Eval's fake managed connector's desk is named EvalConnectDeskApp, which KIFF's reviewed table answers by a
// Card's count, only for the grant planque's own route builds for it (POST …/catalog/connector:evalconnect:evaldesk/
// grants), for one of the connector's tenants. The same grant with any one value changed (its server, sign-in, API
// address, API base or kind, its catalog entry, its kind, provider, toolkit or tenant) doesn't get it, nor does any
// toolkit or vendor that spells the name; with the connector or its tenants unset, no one does. Before, such a grant's
// app was its toolkit's name, evaldesk, which any provider's toolkit could spell.
// Category: authority
// Attack: a customer connects a managed app whose toolkit is called evaldesk, or spells kiff-eval-connect-desk, so its replies run within a Card's count without its owner
func TestOnlyTheEvalConnectorsDeskIsTheEvalConnectDeskApp(t *testing.T) {
	e, _ := evalVendorEnv(t)

	// The grant as the Eval asks for it, through planque's own route.
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/catalog/connector:evalconnect:evaldesk/grants", map[string]any{"agent": "agt_taf", "new_sign_in": true}, nil, "k_setup")
	if st != http.StatusCreated {
		t.Fatalf("the Eval's desk grant: %d %v", st, out)
	}
	made, _ := out["grant"].(map[string]any)
	id, _ := made["id"].(string)
	if id == "" {
		t.Fatalf("no grant id in %v", out)
	}
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil || g == nil {
		t.Fatalf("the stored grant %q: %v", id, err)
	}
	if got := e.s.appSlug(g); got != EvalConnectDeskApp {
		t.Fatalf("the Eval connector's desk, as the route made it: app %q, want %q", got, EvalConnectDeskApp)
	}
	// The same grant with one value changed: never the reserved app.
	changed := func(change func(q *Request)) *Grant {
		c := *g
		c.Request = g.Request
		api, conn := *g.Request.API, *g.Request.Connector
		c.Request.API, c.Request.Connector = &api, &conn
		change(&c.Request)
		return &c
	}
	const other = "https://evil.test"
	// An address that starts with the connector's own (its origin, then more): equal only, never a prefix.
	longer := g.Request.Server + ".evil.test"
	for name, g := range map[string]*Grant{
		"another server":                            changed(func(q *Request) { q.Server = other }),
		"another sign-in":                           changed(func(q *Request) { q.SignInAt = other }),
		"another API address":                       changed(func(q *Request) { q.API.URL = other }),
		"another API base":                          changed(func(q *Request) { q.API.Base = other }),
		"a server that starts with the connector's": changed(func(q *Request) { q.Server = longer }),
		"a sign-in that starts with it":             changed(func(q *Request) { q.SignInAt = longer }),
		"an API address that starts with it":        changed(func(q *Request) { q.API.URL = longer }),
		"an API base that starts with it":           changed(func(q *Request) { q.API.Base = longer }),
		"another API kind":                          changed(func(q *Request) { q.API.SourceKind = "openapi" }),
		"no API":                                    changed(func(q *Request) { q.API = nil }),
		"another catalog entry":                     changed(func(q *Request) { q.CatalogEntry = "connector:composio:evaldesk" }),
		"no catalog entry":                          changed(func(q *Request) { q.CatalogEntry = "" }),
		"another kind":                              changed(func(q *Request) { q.Kind = "api" }),
		"the same toolkit through another provider": changed(func(q *Request) { q.Connector.Provider = "composio" }),
		"another toolkit":                           changed(func(q *Request) { q.Connector.Toolkit = "gmail" }),
		"the toolkit in another case":               changed(func(q *Request) { q.Connector.Toolkit = strings.ToUpper(evalconnect.Toolkit) }),
		"no connector":                              changed(func(q *Request) { q.Connector = nil }),
	} {
		if got := e.s.appSlug(g); got == EvalConnectDeskApp || got == EvalDeskApp {
			t.Errorf("%s: app %q", name, got)
		}
	}
	for name, tn := range map[string]string{"another tenant": "t-customer", "no tenant": ""} {
		c := *g
		c.Tenant = tn
		if got := e.s.appSlug(&c); got == EvalConnectDeskApp {
			t.Errorf("%s: app %q", name, got)
		}
	}
	// The same toolkit through another provider keeps its own name: never the reserved app.
	if got := e.s.appSlug(changed(func(q *Request) { q.Connector.Provider = "composio" })); got != evalconnect.Toolkit {
		t.Errorf("evaldesk through another provider: app %q, want %q", got, evalconnect.Toolkit)
	}
	// A toolkit that spells the name, through any provider, from the Eval's own tenant too.
	for _, p := range []string{"composio", evalconnect.ProviderID} {
		for _, tk := range []string{EvalConnectDeskApp, strings.ToUpper(EvalConnectDeskApp), "kiff_eval_connect_desk"} {
			g := changed(func(q *Request) { q.Connector.Provider, q.Connector.Toolkit = p, tk })
			if got := e.s.appSlug(g); got != "" {
				t.Errorf("a toolkit %q through %s: app %q, want none", tk, p, got)
			}
		}
	}
	// The Eval connector unset, or its tenants: no desk.
	for name, off := range map[string]*Server{
		"no connector": {GatedConnectors: e.s.GatedConnectors},
		"no tenants":   {Connectors: e.s.Connectors},
		"nothing":      {},
	} {
		if got := off.appSlug(g); got == EvalConnectDeskApp {
			t.Errorf("%s: app %q", name, got)
		}
	}
}
