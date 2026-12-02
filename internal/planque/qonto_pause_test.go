package planque

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/appconfig"
)

// Qonto is the owner's only. For any other account the catalog doesn't offer
// it, and a grant asked for by its entry or by its server is refused before
// planque reaches Qonto at all: no sign-in starts. The owner's account is
// offered it and asks for it as before.
func TestQontoIsOfferedAndAskedForOnTheOwnersAccountOnly(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.QontoTenants = map[string]bool{"tnt_owner": true}
	// Whatever planque asks Qonto's sign-in server for: nothing, while paused.
	var reached []string
	e.s.OAuth.HTTP = &http.Client{Transport: applicationTransport(func(r *http.Request) (*http.Response, error) {
		reached = append(reached, r.URL.Host)
		return nil, errors.New("not reached in this test")
	})}
	base := "/v1/accounts/" + tenant + "/catalog"
	if st, out := e.do("GET", base+"?q=qonto", nil, nil, "k_setup"); st != 200 || len(out["entries"].([]any)) != 0 {
		t.Fatalf("catalog: %d %v", st, out)
	}
	if st, out := e.do("POST", base+"/"+QontoEntry+"/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup"); st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("Qonto's entry asked for: %d %v", st, out)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"agent": "agt_taf", "server": qontoServer, "tools": []any{}}, nil, "k_setup"); st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("Qonto's server asked for: %d %v", st, out)
	}
	if len(reached) != 0 {
		t.Fatalf("planque reached Qonto for an account it isn't available to: %v", reached)
	}
	if started, _, _ := e.kv.ScanPage(context.Background(), "SIGNIN#", "", 100); len(started) != 0 {
		t.Fatalf("%d sign-ins started", len(started))
	}
	e.s.QontoTenants = map[string]bool{tenant: true}
	if st, out := e.do("GET", base+"?q=qonto", nil, nil, "k_setup"); st != 200 || len(out["entries"].([]any)) != 1 {
		t.Fatalf("catalog, the owner's account: %d %v", st, out)
	}
	// The owner's account goes on to Qonto's sign-in server, as before.
	e.do("POST", base+"/"+QontoEntry+"/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup")
	if len(reached) == 0 {
		t.Fatal("the owner's account didn't go on to Qonto's sign-in")
	}
	// Lifted (only on the owner's yes), any account is offered it.
	e.s.QontoTenants, e.s.QontoAllAccounts = map[string]bool{}, true
	if st, out := e.do("GET", base+"?q=qonto", nil, nil, "k_setup"); st != 200 || len(out["entries"].([]any)) != 1 {
		t.Fatalf("catalog, lifted: %d %v", st, out)
	}
}

// A Qonto connection an account other than the owner's already has sends
// nothing, read or write, however the call was started (KIFF's permit
// doesn't say whether a run was scheduled), and a Qonto grant it asked for
// before can't be approved. The owner's calls go on.
func TestAQontoConnectionOnAnotherAccountSendsNothing(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.asQonto(g.ID)
	ctx := context.Background()
	e.s.QontoTenants = map[string]bool{"tnt_owner": true}
	res, err := e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(res.Result); !strings.Contains(got, CodeQontoUnavailable) || e.vendor.CallCount() != 0 {
		t.Fatalf("a Qonto call for another account: %s, vendor calls %d", got, e.vendor.CallCount())
	}
	id, digest := e.request()
	e.asQonto(id)
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": digest}, e.phone, "")
	if st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("a Qonto grant approved for another account: %d %v", st, out)
	}
	if now, _ := e.s.loadGrant(ctx, tenant, id); now.Status != StatusPending {
		t.Fatalf("the refused approval changed the grant: %s", now.Status)
	}
	// The owner's Qonto call isn't held (here, refused as a tool Qonto's sign-in doesn't serve).
	e.s.QontoTenants = map[string]bool{tenant: true}
	res, _ = e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
	if strings.Contains(string(res.Result), CodeQontoUnavailable) {
		t.Fatalf("the owner's call was held: %s", res.Result)
	}
}

// Qonto by key (its API on thirdparty.qonto.com) is Qonto too: another account
// asking for it is refused before its description is read, and a key
// connection it already has sends nothing. Qonto's sandbox (staging.qonto.co)
// is another domain.
func TestQontoByKeyIsTheOwnersOnlyToo(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.QontoTenants = map[string]bool{"tnt_owner": true}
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
	g := &Grant{Request: Request{API: &APIRequest{Base: "https://thirdparty.qonto.com/v2"}}}
	if !isQontoGrant(g) {
		t.Fatal("a key grant on Qonto's API isn't Qonto")
	}
}

// A key connection to Qonto on another account sends nothing.
func TestAQontoKeyConnectionOnAnotherAccountSendsNothing(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	g, _ = e.s.loadGrant(ctx, tenant, g.ID)
	g.Request.API = &APIRequest{Base: "https://thirdparty.qonto.com/v2"}
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	e.s.QontoTenants = map[string]bool{"tnt_owner": true}
	res, err := e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 300})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(res.Result); !strings.Contains(got, CodeQontoUnavailable) || e.vendor.CallCount() != 0 {
		t.Fatalf("a Qonto key call for another account: %s, vendor calls %d", got, e.vendor.CallCount())
	}
}

// A published entry on Qonto's domain (Qonto by key) and a registered app on
// Qonto's host are Qonto too: another account isn't offered the entry, and
// asking for either gets 403 qonto_unavailable. The owner's account is
// offered the entry.
func TestQontoEntriesAndAppsByKeyAreTheOwnersOnly(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.QontoTenants = map[string]bool{"tnt_owner": true}
	e.s.CatalogEntries = map[string]CatalogEntry{"qonto-key@1": {ID: "qonto-key@1", Vendor: "Qonto", Title: "Qonto by key",
		API: &apiAsk{URL: "https://thirdparty.qonto.com/openapi.json", Base: "https://thirdparty.qonto.com/v2"}}}
	e.s.Applications = map[string]appconfig.Application{"qontoapp": {Name: "Qonto app", Kind: appconfig.REST, Server: "https://thirdparty.qonto.com/v2"}}
	base := "/v1/accounts/" + tenant + "/catalog"
	_, out := e.do("GET", base+"?q=qonto", nil, nil, "k_setup")
	for _, x := range out["entries"].([]any) {
		if x.(map[string]any)["entry"] == "qonto-key@1" {
			t.Fatal("Qonto by key offered to another account")
		}
	}
	if st, out := e.do("POST", base+"/qonto-key@1/grants", map[string]string{"agent": "agt_taf"}, nil, "k_setup"); st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("Qonto by key's entry asked for: %d %v", st, out)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"agent": "agt_taf", "application": "qontoapp", "tools": []any{}}, nil, "k_setup"); st != 403 || out["code"] != CodeQontoUnavailable {
		t.Fatalf("a registered app on Qonto's host asked for: %d %v", st, out)
	}
	e.s.QontoTenants = map[string]bool{tenant: true}
	found := false
	_, out = e.do("GET", base+"?q=qonto", nil, nil, "k_setup")
	for _, x := range out["entries"].([]any) {
		found = found || x.(map[string]any)["entry"] == "qonto-key@1"
	}
	if !found {
		t.Fatal("Qonto by key not offered to the owner's account")
	}
}
