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

// The Eval's fake desk is named EvalDeskApp, which KIFF's reviewed table
// answers by a Card's count, only for a key grant whose API is at /desk/ on
// the Eval connector's own origin, from one of its tenants. No address that
// only looks like it, no other tenant, and no vendor, toolkit or entry that
// spells the name gets it; with the Eval connector unset, no one does.
// Category: authority
// Attack: a customer's grant points at a host that looks like the Eval's, or names its toolkit kiff-eval-desk, so its replies run within a Card's count without its owner
func TestOnlyTheEvalsOwnDeskIsTheEvalDeskApp(t *testing.T) {
	const origin = "https://vendor.eval.example"
	c, err := evalconnect.New(origin, func(_ context.Context) (string, error) { return "k", nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Connectors: map[string]connector.Provider{evalconnect.ProviderID: c},
		GatedConnectors: map[string]map[string]bool{evalconnect.ProviderID: {"t-eval": true}}}
	grant := func(tenant, url, base string) *Grant {
		return &Grant{Tenant: tenant, Request: Request{API: &APIRequest{URL: url, Base: base}}}
	}
	desk := grant("t-eval", origin+"/desk/openapi.json", origin+"/desk/v1")
	if got := s.appSlug(desk); got != EvalDeskApp {
		t.Fatalf("the Eval's desk: app %q, want %q", got, EvalDeskApp)
	}
	for name, base := range map[string]string{
		"another host":                "https://evil.test/desk/v1",
		"a subdomain":                 "https://x.vendor.eval.example/desk/v1",
		"a host ending the same":      "https://xvendor.eval.example/desk/v1",
		"a trailing dot":              "https://vendor.eval.example./desk/v1",
		"a suffix of the host":        "https://vendor.eval.example.evil.test/desk/v1",
		"the host in the path":        "https://evil.test/vendor.eval.example/desk/v1",
		"a user before the host":      "https://user@vendor.eval.example/desk/v1",
		"another port":                "https://vendor.eval.example:8443/desk/v1",
		"plain http":                  "http://vendor.eval.example/desk/v1",
		"out of /desk/":               "https://vendor.eval.example/desk/../other/v1",
		"an encoded dot":              "https://vendor.eval.example/desk/%2e%2e/other",
		"an encoded slash":            "https://vendor.eval.example/desk%2f..%2fother",
		"a slash encoded into /desk/": "https://vendor.eval.example/desk%2fv1",
		"a letter encoded":            "https://vendor.eval.example/%64esk/v1",
		"a doubled slash":             "https://vendor.eval.example/desk//v1",
		"not /desk/":                  "https://vendor.eval.example/desktop/v1",
		"another path":                "https://vendor.eval.example/v1",
		"a query":                     "https://vendor.eval.example/desk/v1?x=1",
		"a backslash":                 "https://vendor.eval.example/desk\\..\\other",
	} {
		if got := s.appSlug(grant("t-eval", origin+"/desk/openapi.json", base)); got != "" {
			t.Errorf("%s (%s): app %q, want none", name, base, got)
		}
		if got := s.appSlug(grant("t-eval", base, origin+"/desk/v1")); got != "" {
			t.Errorf("%s as the description (%s): app %q, want none", name, base, got)
		}
	}
	// Another tenant, at the very same desk.
	if got := s.appSlug(grant("t-customer", origin+"/desk/openapi.json", origin+"/desk/v1")); got != "" {
		t.Errorf("another tenant: app %q", got)
	}
	// The desk's address through a provider, a catalog entry or a server.
	for name, g := range map[string]*Grant{
		"a provider's":      {Tenant: "t-eval", Request: Request{API: desk.Request.API, Connector: &ConnectorRequest{Provider: "composio", Toolkit: "gmail"}}},
		"a catalog entry's": {Tenant: "t-eval", Request: Request{API: desk.Request.API, CatalogEntry: "some-entry"}},
		"a server's":        {Tenant: "t-eval", Request: Request{API: desk.Request.API, Server: origin + "/desk/mcp"}},
	} {
		if got := s.appSlug(g); got == EvalDeskApp {
			t.Errorf("%s: app %q", name, got)
		}
	}
	// A toolkit that spells the name, from the Eval's own tenant too.
	for _, tk := range []string{EvalDeskApp, strings.ToUpper(EvalDeskApp), "kiff_eval_desk"} {
		g := &Grant{Tenant: "t-eval", Request: Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: tk}}}
		if got := s.appSlug(g); got != "" {
			t.Errorf("a toolkit %q: app %q, want none", tk, got)
		}
	}
	// The Eval connector unset, or its tenants: no desk.
	for name, off := range map[string]*Server{
		"no connector": {GatedConnectors: s.GatedConnectors},
		"no tenants":   {Connectors: s.Connectors},
		"nothing":      {},
	} {
		if got := off.appSlug(desk); got != "" {
			t.Errorf("%s: app %q, want none", name, got)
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
	for name, g := range map[string]*Grant{
		"another server":        changed(func(q *Request) { q.Server = other }),
		"another sign-in":       changed(func(q *Request) { q.SignInAt = other }),
		"another API address":   changed(func(q *Request) { q.API.URL = other }),
		"another API base":      changed(func(q *Request) { q.API.Base = other }),
		"another API kind":      changed(func(q *Request) { q.API.SourceKind = "openapi" }),
		"no API":                changed(func(q *Request) { q.API = nil }),
		"another catalog entry": changed(func(q *Request) { q.CatalogEntry = "connector:composio:evaldesk" }),
		"no catalog entry":      changed(func(q *Request) { q.CatalogEntry = "" }),
		"another kind":          changed(func(q *Request) { q.Kind = "api" }),
		"the same toolkit through another provider": changed(func(q *Request) { q.Connector.Provider = "composio" }),
		"another toolkit":             changed(func(q *Request) { q.Connector.Toolkit = "gmail" }),
		"the toolkit in another case": changed(func(q *Request) { q.Connector.Toolkit = strings.ToUpper(evalconnect.Toolkit) }),
		"no connector":                changed(func(q *Request) { q.Connector = nil }),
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
