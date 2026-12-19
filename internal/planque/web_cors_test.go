package planque

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// tafs on the web reads the answers of three signed routes, from its one
// origin only: a hand's live view and Not now, and a sign-in's live view.
// Echoed, never `*`, never with credentials; the signature stays the check
// (an unsigned call is refused as from any client, and still says the origin
// so the page can read why).
func TestOnlyTheWebsOriginReadsItsHandAndSignInRoutes(t *testing.T) {
	e := chromeEnv(t)
	h := e.s.Handler()
	call := func(method, path, origin, asks string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if asks != "" {
			r.Header.Set("Access-Control-Request-Method", asks)
			r.Header.Set("Access-Control-Request-Headers", "content-type, planque-device-signature")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	routes := []string{
		"/v1/accounts/t1/grants/g1/hands/h1/view",
		"/v1/accounts/t1/grants/g1/hands/h1/decline",
		"/v1/accounts/t1/grants/g1/sign-in",
	}
	for _, path := range routes {
		w := call(http.MethodOptions, path, webOrigin, http.MethodPost)
		if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != webOrigin ||
			w.Header().Get("Access-Control-Allow-Methods") != "POST" || w.Header().Get("Access-Control-Allow-Headers") != webHeaders ||
			w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("preflight %s: %d %v", path, w.Code, w.Header())
		}
		// The call itself, unsigned: refused by the signature check as from any client, and the page may read why.
		w = call(http.MethodPost, path, webOrigin, "")
		if w.Code < 400 || w.Header().Get("Access-Control-Allow-Origin") != webOrigin || w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("unsigned %s: %d %v", path, w.Code, w.Header())
		}
		if !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Origin") {
			t.Fatalf("%s: no Vary: Origin", path)
		}
	}
	// Another origin, a look-alike, another method, or another route gets nothing from it.
	for _, c := range []struct{ method, path, origin, asks string }{
		{http.MethodOptions, routes[0], "https://tafs.kiff.dev.evil", http.MethodPost},
		{http.MethodOptions, routes[0], "http://tafs.kiff.dev", http.MethodPost},
		{http.MethodOptions, routes[0], "https://evil.example", http.MethodPost},
		{http.MethodOptions, routes[0], webOrigin, http.MethodDelete},
		{http.MethodPost, routes[0], "https://evil.example", ""},
		// Not on the web's list: a held send's Send it (done on planque's own page), approve, a key, a disconnect.
		{http.MethodOptions, "/v1/accounts/t1/grants/g1/hands/h1/send", webOrigin, http.MethodPost},
		{http.MethodOptions, "/v1/accounts/t1/grants/g1/approve", webOrigin, http.MethodPost},
		{http.MethodOptions, "/v1/accounts/t1/grants/g1/key", webOrigin, http.MethodPost},
		{http.MethodOptions, "/v1/accounts/t1/grants/g1", webOrigin, http.MethodDelete},
		{http.MethodPost, "/v1/accounts/t1/grants/g1/approve", webOrigin, ""},
	} {
		w := call(c.method, c.path, c.origin, c.asks)
		if w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%+v: %v", c, w.Header())
		}
	}
}

// tafs on the web reads the account's connections (GET grants) from its one
// origin, as the computers do for Coach's "Taking shape": a GET preflight
// with its signature and zone headers, echoed, never `*` or with credentials;
// the signature stays the check. No other method is offered there, and no
// other origin reads it.
func TestOnlyTheWebsOriginReadsTheAccountsGrants(t *testing.T) {
	e := chromeEnv(t)
	h := e.s.Handler()
	const path = "/v1/accounts/t1/grants"
	call := func(method, origin, asks string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if asks != "" {
			r.Header.Set("Access-Control-Request-Method", asks)
			r.Header.Set("Access-Control-Request-Headers", "planque-device-signature, x-time-zone")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := call(http.MethodOptions, webOrigin, http.MethodGet)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != webOrigin ||
		w.Header().Get("Access-Control-Allow-Methods") != "GET" || w.Header().Get("Access-Control-Allow-Headers") != webReadHeaders ||
		w.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("preflight: %d %v", w.Code, w.Header())
	}
	// The read itself, unsigned: refused by the signature check as from any client, and the page may read why.
	w = call(http.MethodGet, webOrigin, "")
	if w.Code < 400 || w.Header().Get("Access-Control-Allow-Origin") != webOrigin || w.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("unsigned: %d %v", w.Code, w.Header())
	}
	if !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Origin") {
		t.Fatal("no Vary: Origin")
	}
	for _, c := range []struct{ method, origin, asks string }{
		{http.MethodOptions, "https://tafs.kiff.dev.evil", http.MethodGet},
		{http.MethodOptions, "http://tafs.kiff.dev", http.MethodGet},
		{http.MethodOptions, "https://evil.example", http.MethodGet},
		{http.MethodOptions, webOrigin, http.MethodPost},
		{http.MethodOptions, webOrigin, http.MethodDelete},
		{http.MethodGet, "https://evil.example", ""},
	} {
		if w := call(c.method, c.origin, c.asks); w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Access-Control-Allow-Methods") != "" {
			t.Errorf("%+v: %v", c, w.Header())
		}
	}
	// The other account routes stay off the web's list.
	for _, p := range []string{"/v1/accounts/t1/connections", "/v1/accounts/t1/asked-grants", "/v1/accounts/t1/agents/a1/grants"} {
		r := httptest.NewRequest(http.MethodOptions, p, nil)
		r.Header.Set("Origin", webOrigin)
		r.Header.Set("Access-Control-Request-Method", http.MethodGet)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: %v", p, w.Header())
		}
	}
}
