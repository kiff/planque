package oauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A server asks no sign-in only by its own answer: it takes the call with no token, and has no protected-resource metadata
// (404 or 410). One that takes the call but names a sign-in, or whose metadata can't be read, or that answers anything
// but a 2xx or a 401, is an error as before, never "no sign-in"; so is a 401 with metadata that can't be read.
func TestOnlyAServerThatTakesACallAndNamesNoSignInAsksNone(t *testing.T) {
	for _, c := range []struct {
		name     string
		mcp, prm int
		noSignIn bool
	}{
		{"200, no metadata", 200, 404, true},
		{"202, metadata gone", 202, 410, true},
		{"200, metadata naming a sign-in", 200, 200, false},
		{"200, metadata that fails", 200, 500, false},
		{"200, metadata asking for a token", 200, 401, false},
		{"403", 403, 404, false},
		{"404", 404, 404, false},
		{"401, metadata that can't be read", 401, 500, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(c.mcp) })
			mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.prm)
				if c.prm == 200 {
					_, _ = w.Write([]byte(`{"resource":"x","authorization_servers":["https://as.example"]}`))
				}
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			_, err := (&Client{AllowHTTP: true}).Discover(context.Background(), srv.URL+"/mcp")
			if got := errors.Is(err, ErrNoSignIn); got != c.noSignIn {
				t.Fatalf("no sign-in %v (%v), want %v", got, err, c.noSignIn)
			}
			if err == nil {
				t.Fatal("discovered a sign-in from a server that named none it could use")
			}
		})
	}
}
