package planque

import (
	"context"
	"strings"
	"testing"
)

// The Eval's fake payments server is named EvalPaymentsApp, whose KIFF table
// classes it as Stripe's own server is, only for a sign-in to its own /mcp from
// one of the named test accounts, as planque's route makes it. The same grant
// from another account, to another host or another path on the fake's host, or
// of another kind, doesn't get it; the fake's host never gets Stripe's app,
// and a test account's sign-in to Stripe's real server keeps it; a toolkit or vendor that spells the name is no app; with no test accounts
// set, no grant is it.
// Category: authority
// Attack: a customer's grant points at a host that looks like the Eval's payments server, or names its toolkit kiff-eval-payments, so its tools take the fake's reviewed classes
func TestOnlyTheEvalsOwnPaymentsServerIsTheEvalPaymentsApp(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	was := evalPaymentsServer
	evalPaymentsServer = serverKey(e.vendor.MCPURL())
	t.Cleanup(func() { evalPaymentsServer = was })
	e.s.ManagedTestTenants = map[string]bool{tenant: true}

	id := e.requestFor("agt_refunds")
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil || g == nil {
		t.Fatalf("the stored grant %q: %v", id, err)
	}
	if got := e.s.appSlug(g); got != EvalPaymentsApp {
		t.Fatalf("the Eval's payments server, as the route made it: app %q, want %q", got, EvalPaymentsApp)
	}
	changed := func(change func(q *Request)) *Grant {
		c := *g
		change(&c.Request)
		return &c
	}
	mcp := e.vendor.MCPURL()
	root := strings.TrimSuffix(mcp, "/mcp")
	// Another host, or the fake's host on another path: no app, and never Stripe's.
	for name, addr := range map[string]string{
		"another host":         "https://evil.test/mcp",
		"a subdomain":          strings.Replace(mcp, "://", "://x.", 1),
		"the host in the path": "https://evil.test/" + strings.TrimPrefix(mcp, "http://"),
		"another path":         root + "/mcp2",
		"a path under it":      root + "/mcp/x",
		"the desk's path":      root + "/desk/v1",
		"the root":             root,
		"a query":              mcp + "?x=1",
	} {
		if got := e.s.appSlug(changed(func(q *Request) { q.Server = addr })); got != "" {
			t.Errorf("%s (%s): app %q, want none", name, addr, got)
		}
	}
	// The same grant with one other value changed.
	for name, c := range map[string]*Grant{
		"a key grant":     changed(func(q *Request) { q.Kind = KindAPIKey }),
		"another kind":    changed(func(q *Request) { q.Kind = "connector" }),
		"a catalog entry": changed(func(q *Request) { q.CatalogEntry = "some-entry" }),
		"a provider's":    changed(func(q *Request) { q.Connector = &ConnectorRequest{Provider: "composio", Toolkit: "stripe"} }),
		"an API":          changed(func(q *Request) { q.API = &APIRequest{URL: mcp, Base: mcp} }),
		"a browser":       changed(func(q *Request) { q.Browser = &BrowserRequest{Sites: []string{"127.0.0.1"}} }),
	} {
		if got := e.s.appSlug(c); got == EvalPaymentsApp {
			t.Errorf("%s: app %q", name, got)
		}
	}
	// Another account, or none, on the fake's own server: no app at all.
	for name, tn := range map[string]string{"an account not on the list": "t-customer", "no account": ""} {
		c := *g
		c.Tenant = tn
		if got := e.s.appSlug(&c); got != "" {
			t.Errorf("%s: app %q, want none", name, got)
		}
	}
	// No test accounts set: no grant is it.
	if got := (&Server{}).appSlug(g); got != "" {
		t.Errorf("no test accounts: app %q, want none", got)
	}
	// The fake's host asking Stripe's own tools is still not Stripe.
	stripeTools := changed(func(q *Request) {
		q.Tools = []ToolRequest{{Tool: "stripe_api_read"}, {Tool: "stripe_api_write"}, {Tool: "stripe_api_details"}}
	})
	if got := e.s.appSlug(stripeTools); strings.EqualFold(got, stripeVendor) || got == "stripe" {
		t.Errorf("the fake's host with Stripe's tool set: app %q", got)
	}
	// A test account's own sign-in to Stripe's real server stays Stripe's: the
	// name is the fake's alone, never every test account's.
	real := changed(func(q *Request) { q.Server = stripeServer })
	if got := e.s.appSlug(real); got != "stripe" {
		t.Errorf("a test account's real Stripe sign-in: app %q, want stripe", got)
	}
	// A toolkit that spells the name, from the test account too.
	for _, tk := range []string{EvalPaymentsApp, strings.ToUpper(EvalPaymentsApp), "kiff_eval_payments"} {
		c := &Grant{Tenant: tenant, Request: Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: tk}}}
		if got := e.s.appSlug(c); got != "" {
			t.Errorf("a toolkit %q: app %q, want none", tk, got)
		}
	}
}
