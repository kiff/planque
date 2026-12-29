package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// askReady puts KIFF's question to the connection's relay, with the credential KIFF's gateway holds for it (or another).
func (e *env) askReady(credential string) (int, map[string]any) {
	e.t.Helper()
	c, ok := e.kiff.Connection(tenant, "list_charges")
	if !ok {
		e.t.Fatal("list_charges is not connected")
	}
	if credential == "" {
		credential = c.Credential
	}
	req, _ := http.NewRequest("POST", c.URL, bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"kiff/ready"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+credential)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Result map[string]any `json:"result"`
		Error  map[string]any `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.Error != nil {
		return resp.StatusCode, out.Error
	}
	return resp.StatusCode, out.Result
}

// KIFF asks a connection, before a call on it waits for a person's yes, whether it's signed in now. The answer is ready, or
// signed out with the words a call gets then, and nothing more: no account, no tool, nothing of a token. Asking reads nothing
// of the app and needs no permit.
//
// Category: authority
// Attack: a person asked to approve a call that can't go, on a connection that's signed out
// Refused: the connection says signed out before anybody is asked; it never says ready for one that isn't
func TestKIFFAsksWhetherAConnectionIsReady(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	calls, refreshes := e.vendor.CallCount(), e.vendor.Refreshes
	if st, out := e.askReady(""); st != 200 || out["ready"] != true || len(out) != 1 {
		t.Fatalf("a connection that works: %d %v", st, out)
	}

	// A new sign-in under way isn't one yet: signed out.
	g.Reconnect = true
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	st, out := e.askReady("")
	if st != 200 || out["ready"] != false || out["code"] != CodeSignedOut || len(out) != 3 {
		t.Fatalf("a new sign-in under way: %d %v", st, out)
	}
	if words, _ := out["words"].(string); !strings.Contains(words, "sign") {
		t.Fatalf("the words: %q", words)
	}

	// Signed out by the vendor.
	g, _ = e.s.loadGrant(ctx, tenant, g.ID)
	g.Reconnect = false
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	tok, it, _ := e.s.openToken(ctx, g)
	tok.Expiry = time.Now().Add(-time.Second)
	_ = e.s.storeToken(ctx, g, tok, &it.Ver)
	_ = e.s.signOut(ctx, g, "why", CauseRefreshRefused)
	if st, out := e.askReady(""); st != 200 || out["ready"] != false || out["code"] != CodeSignedOut {
		t.Fatalf("signed out: %d %v", st, out)
	}
	if e.vendor.CallCount() != calls || e.vendor.Refreshes != refreshes {
		t.Fatalf("asking reached the app: calls %d→%d, refreshes %d→%d", calls, e.vendor.CallCount(), refreshes, e.vendor.Refreshes)
	}

	// Only KIFF's gateway may ask.
	if st, _ := e.askReady("not_the_relays_credential"); st != http.StatusUnauthorized {
		t.Fatalf("another credential: %d", st)
	}
}

// The question isn't a tool: no list of the connection's tools names it.
func TestTheQuestionIsNoTool(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	for _, tool := range e.s.relayTools(context.Background(), g) {
		if b, _ := json.Marshal(tool); strings.Contains(string(b), methodReady) {
			t.Fatalf("a tool names the question: %s", b)
		}
	}
}
