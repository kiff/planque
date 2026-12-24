package planque

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/appconfig"
	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/oauth"
)

// Invariant: Qonto, a bank, is connected on no account
// Category: authority, money
// Attack: it's asked for by its old entry, by its server, or through the managed connector
// Refused: it's offered nowhere, and each is refused before planque reaches the bank at all: no sign-in starts
func TestNoBankIsOfferedNorAskedFor(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.Connectors = map[string]connector.Provider{"fake": fakeCatalogProvider{}}
	// Whatever planque asks the bank's sign-in server for: nothing.
	var reached []string
	e.s.OAuth.HTTP = &http.Client{Transport: applicationTransport(func(r *http.Request) (*http.Response, error) {
		reached = append(reached, r.URL.Host)
		return nil, errors.New("not reached in this test")
	})}
	base := "/v1/accounts/" + tenant + "/catalog"
	if st, out := e.do("POST", base+"/"+QontoEntry+"/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup"); st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("Qonto's entry asked for: %d %v", st, out)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"agent": "agt_taf", "server": "https://mcp.qonto.com/mcp", "tools": []any{}}, nil, "k_setup"); st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("Qonto's server asked for: %d %v", st, out)
	}
	for _, v := range append(e.offered(base), e.offered(base+"?q=qonto")...) {
		if strings.EqualFold(v["title"].(string), "Qonto") {
			t.Fatalf("offered: %v", v)
		}
	}
	if st, out := e.do("GET", base+"/tools?q=qonto%20invoices", nil, nil, "k_setup"); st != 200 || strings.Contains(strings.ToLower(mustJSONString(out["tools"])), "qonto") {
		t.Fatalf("found by a search of tools: %d %v", st, out)
	}
	for _, app := range []string{"qonto", "QONTO", "Qon_to"} {
		if st, out := e.do("POST", base+"/connector:fake:"+app+"/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup"); st != 403 || out["code"] != CodeQontoUnavailable {
			t.Fatalf("asked for through the managed connector as %s: %d %v", app, st, out)
		}
	}
	if len(reached) != 0 {
		t.Fatalf("planque reached the bank: %v", reached)
	}
	if started, _, _ := e.kv.ScanPage(context.Background(), "SIGNIN#", "", 100); len(started) != 0 {
		t.Fatalf("%d sign-ins started", len(started))
	}
}

// A bank connection from before sends nothing, read or write, however the call
// was started (KIFF's permit doesn't say whether a run was scheduled), and a
// grant asked for before can't be approved. It can be disconnected.
func TestABankConnectionFromBeforeSendsNothing(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	asBank(t, e, g.ID)
	ctx := context.Background()
	res, err := e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(res.Result); !strings.Contains(got, CodeQontoUnavailable) || e.vendor.CallCount() != 0 {
		t.Fatalf("a call to the bank: %s, vendor calls %d", got, e.vendor.CallCount())
	}
	id, digest := e.request()
	asBank(t, e, id)
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, e.phone, "")
	if st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("a grant on the bank approved: %d %v", st, out)
	}
	if now, _ := e.s.loadGrant(ctx, tenant, id); now.Status != StatusPending {
		t.Fatalf("the refused approval changed the grant: %s", now.Status)
	}
	if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, e.phone, ""); st != 200 {
		t.Fatalf("the old connection can't be disconnected: %d %v", st, out)
	}
}

// By key (its API on thirdparty.qonto.com) it's refused too, before its
// description is read.
func TestNoBankByAKeyEither(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	body := map[string]any{"kind": "api_key", "agent": "agt_taf", "tools": []any{},
		"api": map[string]any{"url": "https://thirdparty.qonto.com/openapi.json", "base": "https://thirdparty.qonto.com/v2", "auth": map[string]any{"in": "header", "name": "Authorization"}}}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", body, nil, "k_setup"); st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("Qonto by key asked for: %d %v", st, out)
	}
	for raw, want := range map[string]bool{
		"https://thirdparty.qonto.com/v2": true, "https://mcp.qonto.com/mcp": true, "https://QONTO.com": true,
		"https://thirdparty-sandbox.staging.qonto.co": false, "https://notqonto.com": false, "https://qonto.com.example": false, "": false,
	} {
		if onQonto(raw) != want {
			t.Errorf("onQonto(%q) = %v", raw, !want)
		}
	}
	for name, g := range map[string]*Grant{
		"its server":      {Request: Request{Server: "https://mcp.qonto.com/mcp"}},
		"its sign-in":     {Request: Request{Server: "https://tools.example/mcp"}, Vendor: oauth.Metadata{Resource: "https://mcp.qonto.com"}},
		"its key":         {Request: Request{API: &APIRequest{Base: "https://thirdparty.qonto.com/v2"}}},
		"its managed app": {Request: Request{Connector: &ConnectorRequest{Provider: "p", Toolkit: "QONTO"}}},
	} {
		if !isQontoGrant(g) {
			t.Errorf("a grant by %s isn't the bank's", name)
		}
	}
}

// A server at another address can't sign in at the bank: a server's metadata
// names that server and no other, so it's refused once read, and no sign-in
// starts.
func TestNoBankBehindAnotherAddress(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.OAuth.HTTP = &http.Client{Transport: applicationTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.Path, "oauth-protected-resource"):
			return profileResponse(200, `{"resource":"https://mcp.qonto.com","authorization_servers":["https://mcp.qonto.com"],"scopes_supported":["client.read"]}`), nil
		case strings.Contains(r.URL.Path, "oauth-authorization-server"):
			return profileResponse(200, `{"issuer":"https://mcp.qonto.com","authorization_endpoint":"https://mcp.qonto.com/a","token_endpoint":"https://mcp.qonto.com/t","registration_endpoint":"https://mcp.qonto.com/r","code_challenge_methods_supported":["S256"]}`), nil
		}
		res := profileResponse(401, `{}`)
		res.Header.Set("WWW-Authenticate", `Bearer resource_metadata="https://tools.example/.well-known/oauth-protected-resource"`)
		return res, nil
	})}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"agent": "agt_taf", "server": "https://tools.example/mcp", "tools": []any{}}, nil, "k_setup")
	if st < 400 || out["grant"] != nil {
		t.Fatalf("a sign-in at the bank under another address: %d %v", st, out)
	}
	if started, _, _ := e.kv.ScanPage(context.Background(), "SIGNIN#", "", 100); len(started) != 0 {
		t.Fatalf("%d sign-ins started", len(started))
	}
}

// A key connection to the bank from before sends nothing.
func TestABankKeyConnectionFromBeforeSendsNothing(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	g, _ = e.s.loadGrant(ctx, tenant, g.ID)
	g.Request.API = &APIRequest{Base: "https://thirdparty.qonto.com/v2"}
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	res, err := e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(res.Result); !strings.Contains(got, CodeQontoUnavailable) || e.vendor.CallCount() != 0 {
		t.Fatalf("a call by the bank's key: %s, vendor calls %d", got, e.vendor.CallCount())
	}
}

// A published entry on the bank's domain and a registered app on its host are
// the bank too: the entry is offered to nobody, and asking for either gets
// 403 qonto_unavailable.
func TestNoBankByAnEntryOrARegisteredApp(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.CatalogEntries = map[string]CatalogEntry{"qonto-key@1": {ID: "qonto-key@1", Vendor: "Qonto", Title: "Qonto by key",
		API: &apiAsk{URL: "https://thirdparty.qonto.com/openapi.json", Base: "https://thirdparty.qonto.com/v2"}}}
	e.s.Applications = map[string]appconfig.Application{"qontoapp": {Name: "Qonto app", Kind: appconfig.REST, Server: "https://thirdparty.qonto.com/v2"}}
	base := "/v1/accounts/" + tenant + "/catalog"
	_, out := e.do("GET", base+"?q=qonto", nil, nil, "k_setup")
	for _, x := range out["entries"].([]any) {
		if x.(map[string]any)["entry"] == "qonto-key@1" {
			t.Fatal("Qonto by key offered")
		}
	}
	if st, out := e.do("POST", base+"/qonto-key@1/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup"); st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("Qonto by key's entry asked for: %d %v", st, out)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"agent": "agt_taf", "application": "qontoapp", "tools": []any{}}, nil, "k_setup"); st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("a registered app on Qonto's host asked for: %d %v", st, out)
	}
}

// offered is the catalog's entries.
func (e *env) offered(base string) (out []map[string]any) {
	e.t.Helper()
	st, page := e.do("GET", base, nil, nil, "k_setup")
	if st != 200 {
		e.t.Fatalf("catalog: %d %v", st, page)
	}
	for _, v := range page["entries"].([]any) {
		out = append(out, v.(map[string]any))
	}
	return out
}

// asBank puts a grant on the bank's own server, as one from before stands.
func asBank(t *testing.T, e *env, id string) {
	t.Helper()
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	g.Request.Server = "https://mcp.qonto.com/mcp"
	if err := e.s.saveGrant(context.Background(), g); err != nil {
		t.Fatal(err)
	}
}
