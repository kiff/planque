package planque

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/oauth"
)

// liveVendorsEnv, set to 1, lets the in-process tests reach Stripe's and
// Qonto's own servers to find how to sign in, as they did before, and runs
// TestTheVendorsStillSignInAsTheFakesSay against them. Unset, their sign-in
// discovery is answered by vendorFakes, so no unit test needs a vendor up.
const liveVendorsEnv = "PLANQUE_LIVE_VENDORS"

func liveVendors() bool { return os.Getenv(liveVendorsEnv) == "1" }

// A vendor's sign-in discovery as planque reads it (oauth.Client.Discover): a
// 401 to the MCP initialize naming the protected resource metadata, that
// metadata, and its authorization server's metadata. The values are the
// vendors' public documents as read on 2 Dec 2026; TestTheVendorsStillSignInAsTheFakesSay
// compares them with the real servers when liveVendorsEnv is set.
type fakeVendor struct {
	server    string   // the MCP server planque asks
	resource  string   // the protected resource it names
	issuer    string   // its authorization server
	endpoints string   // where the issuer's authorize, token and register endpoints are
	revoke    string   // its revocation endpoint; "" when it lists none
	scopes    []string // the scopes it lists
}

var fakeVendors = []fakeVendor{
	// Stripe's issuer has a path, so its metadata is at the path-inserted
	// address (RFC 8414 §3.1): /.well-known/oauth-authorization-server/mcp.
	{server: stripeServer, resource: stripeServer, issuer: "https://access.stripe.com/mcp",
		endpoints: "https://access.stripe.com/mcp/oauth2", revoke: "https://access.stripe.com/mcp/oauth2/revoke",
		scopes: []string{"mcp"}},
	// Qonto's MCP server is its own authorization server, and lists no
	// revocation endpoint.
	{server: qontoServer, resource: "https://mcp.qonto.com", issuer: "https://mcp.qonto.com",
		endpoints: "https://mcp.qonto.com", scopes: qontoListed},
}

// vendorFakes answers the fake vendors' discovery requests and sends every
// other request on to next.
type vendorFakes struct {
	next http.RoundTripper
	mux  *http.ServeMux
}

func newVendorFakes(t *testing.T) *http.Client {
	t.Helper()
	mux := http.NewServeMux()
	for _, v := range fakeVendors {
		prm := oauthWellKnown(v.resource, "oauth-protected-resource")
		mux.HandleFunc(muxPattern("POST", v.server), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+prm+`"`)
			w.WriteHeader(http.StatusUnauthorized)
		})
		mux.HandleFunc(muxPattern("GET", prm), func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"resource": v.resource, "authorization_servers": []string{v.issuer},
				"scopes_supported": v.scopes, "bearer_methods_supported": []string{"header"}})
		})
		mux.HandleFunc(muxPattern("GET", oauthWellKnown(v.issuer, "oauth-authorization-server")), func(w http.ResponseWriter, r *http.Request) {
			doc := map[string]any{"issuer": v.issuer,
				"authorization_endpoint": v.endpoints + "/authorize", "token_endpoint": v.endpoints + "/token",
				"registration_endpoint": v.endpoints + "/register", "scopes_supported": v.scopes,
				"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
				"grant_types_supported": []string{"authorization_code", "refresh_token"}, "response_types_supported": []string{"code"}}
			if v.revoke != "" {
				doc["revocation_endpoint"] = v.revoke
			}
			writeJSON(w, http.StatusOK, doc)
		})
	}
	return &http.Client{Transport: vendorFakes{next: http.DefaultTransport, mux: mux}}
}

func (f vendorFakes) RoundTrip(r *http.Request) (*http.Response, error) {
	// The mux matches a server-side request: its Host set, its path never empty.
	in := r.Clone(r.Context())
	in.Host = r.URL.Host
	if in.URL.Path == "" {
		in.URL.Path = "/"
	}
	if _, pattern := f.mux.Handler(in); pattern == "" || r.URL.Scheme != "https" {
		return f.next.RoundTrip(r)
	}
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, in)
	return w.Result(), nil
}

// muxPattern is the ServeMux pattern for method on exactly the address u.
func muxPattern(method, u string) string {
	_, rest, _ := strings.Cut(u, "://")
	host, path, _ := strings.Cut(rest, "/")
	if path == "" {
		return method + " " + host + "/{$}" // the host's root, not every path under it
	}
	return method + " " + host + "/" + path
}

// oauthWellKnown is oauth's well-known address for id (RFC 8414 §3.1).
func oauthWellKnown(id, name string) string {
	scheme, rest, _ := strings.Cut(id, "://")
	host, path, _ := strings.Cut(rest, "/")
	return scheme + "://" + host + "/.well-known/" + name + strings.TrimSuffix("/"+path, "/")
}

// The fakes say what planque needs of each vendor's sign-in: run with
// PLANQUE_LIVE_VENDORS=1, the vendors' own servers must still say it.
func TestTheVendorsStillSignInAsTheFakesSay(t *testing.T) {
	c := &oauth.Client{}
	if !liveVendors() {
		c.HTTP = newVendorFakes(t)
	}
	for _, v := range fakeVendors {
		m, err := c.Discover(context.Background(), v.server)
		if err != nil {
			t.Fatalf("%s: %v", v.server, err)
		}
		if m.Resource != v.resource || m.Issuer != v.issuer {
			t.Errorf("%s: resource %q, issuer %q; the fake says %q, %q", v.server, m.Resource, m.Issuer, v.resource, v.issuer)
		}
		if m.Authorization != v.endpoints+"/authorize" || m.Token != v.endpoints+"/token" || m.Registration != v.endpoints+"/register" {
			t.Errorf("%s: endpoints %q, %q, %q; the fake's are under %q", v.server, m.Authorization, m.Token, m.Registration, v.endpoints)
		}
		if m.Revocation != v.revoke {
			t.Errorf("%s: revocation endpoint %q; the fake's is %q", v.server, m.Revocation, v.revoke)
		}
		for _, s := range v.scopes {
			if !slices.Contains(m.Scopes, s) {
				t.Errorf("%s doesn't list %q, which the fake does", v.server, s)
			}
		}
	}
}

// vendorClient is the in-process env's sign-in discovery client: the vendor
// fakes, or the live network when liveVendorsEnv is set.
func vendorClient(t *testing.T) *http.Client {
	if liveVendors() {
		return nil
	}
	return newVendorFakes(t)
}
