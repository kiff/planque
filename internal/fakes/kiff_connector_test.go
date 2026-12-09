package fakes

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kiff/planque/internal/kiff"
)

// The fake KIFF refuses a connector key as KIFF's middleware does: on a route
// of KIFF's API outside the connector routes, 403 connector_key_forbidden,
// before the route's own handler runs. So a KIFF route planque starts calling
// with a connector key, and KIFF doesn't serve to one, fails a test here, not
// silently in production (a refused read of KIFF's switches pauses every
// hosted session).
func TestTheFakeKIFFRefusesAConnectorKeyOutsideItsRoutes(t *testing.T) {
	k := NewKIFF()
	k.Keys["conn"] = kiff.Me{APIKey: true, TenantID: "tnt_c", Roles: []string{"connector"}}
	k.Keys["runtime"] = kiff.Me{APIKey: true, TenantID: "tnt_c", AgentID: "agt_1", Roles: []string{"runtime"}}
	k.Keys["person"] = kiff.Me{TenantID: "tnt_c", Capabilities: []string{"tools.connect"}}
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()

	call := func(key, method, path string, body any) (int, string) {
		t.Helper()
		var b []byte
		if body != nil {
			b, _ = json.Marshal(body)
		}
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var got map[string]any
		_ = json.NewDecoder(res.Body).Decode(&got)
		e, _ := got["error"].(string)
		return res.StatusCode, e
	}

	// The connector routes planque reads with a connector key answer as before.
	for _, c := range []struct{ method, path string }{
		{"GET", "/v1/me"},
		{"GET", "/v1/switches"},
		{"GET", "/v1/halt"},
		{"GET", "/v1/agents/agt_1/halt"},
		{"GET", "/v1/agents/agt_1~trial/halt"},
	} {
		if status, e := call("conn", c.method, c.path, nil); status != 200 {
			t.Errorf("%s %s with a connector key: %d %q, want 200", c.method, c.path, status, e)
		}
	}
	reads := k.SwitchReads

	// Anywhere else in KIFF's API, a connector key is refused before the route runs.
	for _, c := range []struct{ method, path string }{
		{"POST", "/v1/account-deletions/status"},
		{"GET", "/v1/deletion-steps/tnt_c"},
		{"GET", "/v1/switches/hosted_browser"},
		{"POST", "/v1/switches"},
		{"GET", "/v1/agents/agt_1/halt/more"},
	} {
		if status, e := call("conn", c.method, c.path, map[string]string{"intent": "x"}); status != 403 || e != "connector_key_forbidden" {
			t.Errorf("%s %s with a connector key: %d %q, want 403 connector_key_forbidden", c.method, c.path, status, e)
		}
	}
	if k.SwitchReads != reads {
		t.Errorf("a refused call reached the switches' handler: %d reads, want %d", k.SwitchReads, reads)
	}

	// Only a connector key is held to them: another key, or a person's
	// session, reaches the route's own handler and its own answer.
	if status, e := call("runtime", "POST", "/v1/account-deletions/status", map[string]string{}); e == "connector_key_forbidden" {
		t.Errorf("a runtime key was refused as a connector key: %d %q", status, e)
	}
	if status, e := call("person", "POST", "/v1/account-deletions/status", map[string]string{}); e == "connector_key_forbidden" {
		t.Errorf("a person's session was refused as a connector key: %d %q", status, e)
	}

	// The gateway (/v1/connections) checks its caller itself: a connector key lists its connections there.
	if status, e := call("conn", "GET", "/v1/connections", nil); e == "connector_key_forbidden" {
		t.Errorf("GET /v1/connections with a connector key: %d %q, the gateway isn't KIFF's API", status, e)
	}
}
