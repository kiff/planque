package planque

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/rest"
	"github.com/kiff/planque/internal/seal"
	"github.com/kiff/planque/internal/store"
)

// newInProcessEnv exercises the real HTTP handlers, signatures and permits
// through an injected transport. It needs no listening port or live service.
func newInProcessEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, kiff: fakes.NewKIFF(), kv: &store.Memory{}, app: &app{}, url: "https://planque.example"}
	e.kiff.Issuer = "https://kiff.example"
	e.kiff.EventSecret = "kiff-event-secret"
	e.kiff.Keys = map[string]kiff.Me{
		"k_connector": {APIKey: true, TenantID: tenant, Roles: []string{"connector"}, Capabilities: []string{"read", "tools.connect"}},
		"k_setup":     {APIKey: true, TenantID: tenant, AgentID: "agt_setup"},
		"k_taf":       {APIKey: true, TenantID: tenant, AgentID: "agt_taf"},
		"k_other":     {APIKey: true, TenantID: "tnt_other", AgentID: "agt_other"},
	}
	e.kiff.Cards["k_taf"] = map[string]int64{}
	var handler http.Handler
	e.client = &http.Client{Transport: applicationTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch r.URL.Host {
		case "planque.example":
			handler.ServeHTTP(w, r)
		case "kiff.example":
			e.kiff.Handler().ServeHTTP(w, r)
		case "app.example":
			e.app.mu.Lock()
			e.app.last = map[string]string{"confirm": r.URL.Query().Get("confirm")}
			e.app.mu.Unlock()
			_, _ = w.WriteString("app opened")
		default:
			t.Fatalf("unexpected in-process request host %s", r.URL.Host)
		}
		return w.Result(), nil
	})}
	e.kiff.HTTP = e.client
	e.s = &Server{BaseURL: e.url, AppReturn: "https://app.example/signed-in", KV: e.kv, Sealer: &seal.Local{Key: make([]byte, 32)},
		KIFF:    &kiff.Client{API: e.kiff.Issuer, Gateway: e.kiff.Issuer, HTTP: e.client, ClassifySecret: func(context.Context) (string, error) { return e.kiff.EventSecret, nil }},
		Permits: &permit.Verifier{Issuer: e.kiff.Issuer, Keys: &permit.JWKS{URL: e.kiff.Issuer + "/.well-known/kiff-permit-keys.json", HTTP: e.client}},
		OAuth:   &oauth.Client{HTTP: vendorClient(t)}, MCP: &mcp.Client{}, REST: &rest.Client{},
		ManagedTestTenants: map[string]bool{tenant: true},
		// The test account is the owner's here: Qonto is available to it.
		QontoTenants: map[string]bool{tenant: true},
		// On K4, as every account once KIFF's default is on (money_floor.go;
		// its own tests turn it off).
		// And KIFF asks on every call of a tool without a reviewed row there,
		// so the vendor servers these tests stand up are served; the floor
		// without that mark is tested in money_floor_test.go.
		// The hosted browser is offered to the test account only; the offer
		// gate's own tests use other accounts (browser_offer_test.go).
		BrowserOffer: BrowserOffer{Tenants: map[string]bool{tenant: true}},
		// No robots.txt on the tests' sites (a 404: all allowed); the check
		// itself is tested in chrome_robots_test.go.
		RobotsGet: func(context.Context, string) (int, []byte, error) { return 404, nil, nil }}
	handler = e.s.Handler()
	e.phone = e.device("dev_phone")
	return e
}
