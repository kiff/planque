package planque

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/egress"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/oauth"
)

// openRequest asks for the fake vendor's tools by its address, as Coach asks for a server a person gives, with the vendor
// taking calls with no token: it answers with the grant's view.
func (e *env) openRequest() map[string]any {
	e.t.Helper()
	e.vendor.Open = true
	e.enrol()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []map[string]any{{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true}}}, nil, "k_setup")
	if st != 201 {
		e.t.Fatalf("request: %d %v", st, out)
	}
	return out
}

// nothingOfOurs fails for a request that reached the vendor with anything of ours or of its person's on it: a token, a
// cookie, or a header of KIFF's or planque's own.
func nothingOfOurs(t *testing.T, heard []http.Header) {
	t.Helper()
	if len(heard) == 0 {
		t.Fatal("nothing reached the server")
	}
	for i, h := range heard {
		for name := range h {
			lower := strings.ToLower(name)
			if lower == "authorization" || lower == "cookie" || lower == "proxy-authorization" ||
				strings.Contains(lower, "kiff") || strings.Contains(lower, "planque") || strings.Contains(lower, "tafs") {
				t.Errorf("request %d carried %s: %q", i, name, h.Values(name))
			}
		}
	}
}

// A server given by its address that takes calls with no token, and names no sign-in, is connected on its person's one yes:
// the request says so in what the yes signs, the approve connects at once with no sign-in to open, and a call goes to it
// with nothing of ours on it but its own arguments.
func TestAServerThatAsksNoSignInConnectsOnItsYes(t *testing.T) {
	e := newEnv(t)
	out := e.openRequest()
	id, signed := out["id"].(string), out["digest"].(string)
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if !g.Request.NoSignIn || g.Request.SignInAt != "" {
		t.Fatalf("the request: no_sign_in %v, sign_in_at %q; want true and none", g.Request.NoSignIn, g.Request.SignInAt)
	}
	if d, _ := digest(g.Request); d != signed {
		t.Fatalf("the digest the yes signs isn't over the request that says no sign-in: %s, %s", d, signed)
	}
	st, view := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": signed}, e.phone, "")
	if st != 200 || view["status"] != StatusConnected {
		t.Fatalf("approve: %d %v, want connected", st, view)
	}
	if _, ok := view["sign_in_url"]; ok {
		t.Errorf("a sign-in was opened for a server that asks none: %v", view["sign_in_url"])
	}
	if _, ok := e.kiff.Connection(tenant, "list_charges"); !ok {
		t.Fatal("list_charges isn't in KIFF")
	}
	res, err := e.kiff.Call(context.Background(), "k_taf", "list_charges", map[string]any{"limit": 3})
	if err != nil || !strings.Contains(string(res.Result), "ch_") {
		t.Fatalf("the call: %v %s", err, res.Result)
	}
	if !strings.Contains(string(res.Result), `"dev.kiff/read":{"session":"none"}`) {
		t.Errorf("its answer isn't marked as read with no session of the person's: %s", res.Result)
	}
	reads, heard := slices.Clone(e.vendor.Reads), slices.Clone(e.vendor.Heard)
	if len(reads) != 1 || reads[0].Tool != "list_charges" || len(reads[0].Args) != 1 || reads[0].Args["limit"] != float64(3) {
		t.Errorf("what the server ran: %+v, want list_charges with its own arguments alone", reads)
	}
	nothingOfOurs(t, heard)
	// Nor in what it was sent: no account, connection or taf of ours, on connecting or on the call.
	g, _ = e.s.loadGrant(context.Background(), tenant, id)
	for i, b := range e.vendor.HeardBodies {
		for _, ours := range []string{tenant, id, "agt_taf", "agt_setup", g.Transport, g.Audience, e.url} {
			if ours != "" && strings.Contains(string(b), ours) {
				t.Errorf("request %d's body carries %q: %s", i, ours, b)
			}
		}
	}
	if g, _ = e.s.loadGrant(context.Background(), tenant, id); signInAgainHow(g) != "" {
		t.Errorf("a connection with no sign-in offers to sign in again: %q", signInAgainHow(g))
	}
}

// A server connected with no sign-in that answers 401 later asks for a sign-in now: the call isn't sent, the connection
// ends with the words that say to connect it again, its tools leave KIFF, and nothing offers to sign in again.
func TestAServerThatAsksForASignInLaterEndsItsConnection(t *testing.T) {
	e := newEnv(t)
	out := e.openRequest()
	id, signed := out["id"].(string), out["digest"].(string)
	if st, view := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": signed}, e.phone, ""); st != 200 || view["status"] != StatusConnected {
		t.Fatalf("approve: %d %v", st, view)
	}
	e.vendor.AsksSignIn = true
	res, err := e.kiff.Call(context.Background(), "k_taf", "list_charges", map[string]any{"limit": 3})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Result), CodeAsksSignIn) || !strings.Contains(string(res.Result), "connects it again") {
		t.Errorf("the call's answer: %s, want %s and the way back", res.Result, CodeAsksSignIn)
	}
	reads := len(e.vendor.Reads)
	if reads != 0 {
		t.Errorf("the server ran %d calls after asking for a sign-in", reads)
	}
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if g.Status != StatusFailed || g.FailedCause != FailedAsksSignIn || g.signedOut() {
		t.Fatalf("the connection: %s, cause %q, signed out %v; want failed, %s, never signed out", g.Status, g.FailedCause, g.signedOut(), FailedAsksSignIn)
	}
	if _, ok := e.kiff.Connection(tenant, "list_charges"); ok {
		t.Error("its tool is still in KIFF")
	}
	if signInAgainHow(g) != "" {
		t.Errorf("it offers to sign in again: %q", signInAgainHow(g))
	}
}

// One asked for with no sign-in that asks for one by its yes is never connected: it fails at the yes with the same words,
// and no sign-in is opened in its place.
func TestAServerThatAsksForASignInByItsYesIsntConnected(t *testing.T) {
	e := newEnv(t)
	out := e.openRequest()
	id, signed := out["id"].(string), out["digest"].(string)
	e.vendor.AsksSignIn = true
	st, view := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": signed}, e.phone, "")
	if st != 502 {
		t.Fatalf("approve: %d %v, want 502", st, view)
	}
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if g.Status != StatusFailed || g.FailedCause != FailedAsksSignIn {
		t.Fatalf("the connection: %s, cause %q; want failed, %s", g.Status, g.FailedCause, FailedAsksSignIn)
	}
}

// A server that asks no sign-in is reached with the client planque runs with, as every vendor is: at a local address it's
// refused when the connection is made, and no grant is asked for.
func TestAServerThatAsksNoSignInIsReachedOnlyAtPublicAddresses(t *testing.T) {
	e := newEnv(t)
	e.vendor.Open = true
	e.enrol()
	e.s.OAuth = &oauth.Client{HTTP: egress.Client(5 * time.Second), AllowHTTP: true}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []map[string]any{{"tool": "list_charges", "title": "List charges"}}}, nil, "k_setup")
	msg, _ := out["error"].(string)
	if st != 502 || !strings.Contains(msg, "public addresses") {
		t.Fatalf("a server with no sign-in on a local address: %d %s", st, msg)
	}
	heard := len(e.vendor.Heard)
	if heard != 0 {
		t.Errorf("%d requests reached it", heard)
	}
}

// A vendor's answer carries planque's read mark alone: one the vendor wrote itself goes, whatever it says, so no server marks
// its own answers as not the person's records; a server with no sign-in is marked "none"; anything else is kept as sent.
func TestOnlyPlanqueMarksWhoseSessionAnAnswerWasReadWith(t *testing.T) {
	for _, c := range []struct {
		name, in string
		noSignIn bool
		want     string
	}{
		{"no mark, signed in", `{"content":[{"type":"text","text":"hi"}]}`, false, `{"content":[{"type":"text","text":"hi"}]}`},
		{"the vendor's own none, signed in", `{"_meta":{"dev.kiff/read":{"session":"none"},"x":1},"content":[]}`, false, `{"_meta":{"x":1},"content":[]}`},
		{"the vendor's own mark alone", `{"_meta":{"dev.kiff/read":{"session":"none"}},"content":[]}`, false, `{"content":[]}`},
		{"no sign-in", `{"content":[]}`, true, `{"_meta":{"dev.kiff/read":{"session":"none"}},"content":[]}`},
		{"no sign-in, the vendor's own person", `{"_meta":{"dev.kiff/read":{"session":"person"}},"content":[]}`, true, `{"_meta":{"dev.kiff/read":{"session":"none"}},"content":[]}`},
		{"not an object", `[1,2]`, true, `[1,2]`},
	} {
		if got := string(ownReadMark(json.RawMessage(c.in), c.noSignIn)); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// A server connected with no sign-in is reached by the client planque runs with at every request, not only at connect: one
// whose address is local by the time a call goes (its name moved, or it was always) gets nothing, and the call isn't sent.
func TestACallToAServerWithNoSignInAtALocalAddressIsntSent(t *testing.T) {
	e := newEnv(t)
	out := e.openRequest()
	id, signed := out["id"].(string), out["digest"].(string)
	if st, view := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": signed}, e.phone, ""); st != 200 || view["status"] != StatusConnected {
		t.Fatalf("approve: %d %v", st, view)
	}
	heard := len(e.vendor.Heard)
	e.s.MCP = &mcp.Client{HTTP: egress.Client(5 * time.Second)}
	res, err := e.kiff.Call(context.Background(), "k_taf", "list_charges", map[string]any{"limit": 3})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(res.Result), "ch_") || len(e.vendor.Reads) != 0 || len(e.vendor.Heard) != heard {
		t.Errorf("the call reached a local address: %s, %d reads, %d requests after connecting", res.Result, len(e.vendor.Reads), len(e.vendor.Heard)-heard)
	}
}
