package planque

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/oauth"
)

// signedInAtStripe is a sign-in at Stripe's own page that another taf already uses, in test mode.
func signedInAtStripe(t *testing.T, e *env) *Grant {
	t.Helper()
	// Stripe's server is never asked by a test: it can't be reached, which leaves a sign-in as it is.
	e.s.MCP = &mcp.Client{HTTP: &http.Client{Transport: applicationTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("not reached")
	})}}
	_, g := stripeSignedInWithItsDescriber(t, e)
	test := false
	g.AccountLive = &test
	g.Request.AgentName = "Lookups"
	g.Approval = &Approval{Subject: "owner"}
	g.Request.Tools = append(g.Request.Tools, ToolRequest{Tool: stripeRead, Name: "read_a_charge", Title: "Look up a charge", ReadOnly: true,
		Fixed:     map[string]json.RawMessage{stripeOperation: json.RawMessage(`"` + stripeGetCharge + `"`)},
		Arguments: map[string]Argument{"charge": {Path: narrowedParams + ".id", Type: "string", Required: true}}})
	if err := e.s.storeToken(t.Context(), g, oauth.Token{Access: "a sign-in"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.s.saveGrant(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	return g
}

// Somebody signed in to Stripe, who has a taf on it, asks another to refund: it's asked for on the sign-in that's there, whole
// and reviewed, and their yes is one with no second sign-in. Coach had asked them to sign in again.
func TestAnotherTafsRefundGoesOnTheSignInThatsThere(t *testing.T) {
	e := newInProcessEnv(t)
	e.enrol()
	e.s.StripeRefunds = true
	from := signedInAtStripe(t, e)
	// On the first taf's own connection it isn't taken, and the answer says the way.
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+from.ID+"/tools", map[string]any{"tools": refundAsk(false)}, nil, "k_setup")
	if st != 409 || out["code"] != CodeCoachRequest || !strings.Contains(out["error"].(string), `request {reuse: "`+from.ID+`"}`) {
		t.Fatalf("the way there: %d %v", st, out)
	}
	st, out = e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": from.ID, "agent": "agt_refunds", "agent_name": "Refunds", "tools": refundAsk(false)}, nil, "k_setup")
	if st != 201 || out["status"] != StatusPending || out["mode"] != "test" {
		t.Fatalf("on the sign-in: %d %v", st, out)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, out["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range g.Request.Tools {
		names = append(names, tool.Tool)
	}
	if want := []string{stripeDetails, stripeRead, stripeRead, stripeRead, stripeWrite}; !slices.Equal(names, want) || !g.SignedIn || g.TokenOf != from.ID || len(g.Request.Profile) == 0 {
		t.Fatalf("its request: %v, signed in %v, of %q", names, g.SignedIn, g.TokenOf)
	}
	if text := out["text"].(string); strings.Contains(text, "You will sign in") || !strings.Contains(text, "no second sign-in") {
		t.Errorf("the card: %q", text)
	}
}

// Coach asks for a new key, or a sign-in, to an app its person has connected: it's told what they have, before anybody is asked
// for anything. They're told only of what they approved themselves, and a new one is theirs to ask for.
func TestAnAppThatsConnectedIsSaidBeforeAnotherIsAsked(t *testing.T) {
	e, v := stripeShop(t)
	keysSayTheirMode(t, v)
	st, out := e.askAPIGrant(v, deposit(nil), map[string]any{"agent_name": "Deposits"})
	id := out["id"].(string)
	second := func(extra map[string]any) (int, map[string]any) {
		t.Helper()
		body := map[string]any{"agent": "agt_other"}
		for k, x := range extra {
			body[k] = x
		}
		return e.askAPIGrant(v, deposit(func(m map[string]any) { m["name"] = "take_deposit_2" }), body)
	}
	waiting := len(listed(t, e, ""))
	// Not given its key yet: nothing is connected.
	if st2, o := second(map[string]any{"person": "owner"}); st2 != 201 {
		t.Fatalf("while the first waits: %d %v", st2, o)
	}
	if st, out = e.giveKey(id, out["digest"].(string), v.key); st != 200 {
		t.Fatalf("key: %d %v", st, out)
	}
	before := len(listed(t, e, ""))
	st, out = second(map[string]any{"person": "owner"})
	said, _ := out["error"].(string)
	if st != 400 || out["code"] != CodeCoachRequest || out["field"] != "reuse" || out["want"] != id {
		t.Fatalf("connected: %d %v", st, out)
	}
	for _, want := range []string{`reuse "` + id + `"`, "by a key", "mode: Test", "used by Deposits", "new_sign_in: true"} {
		if !strings.Contains(said, want) {
			t.Errorf("%q isn't in %q", want, said)
		}
	}
	if now := len(listed(t, e, "")); now != before || waiting > before {
		t.Errorf("it left a request: %d, were %d", now, before)
	}
	for name, extra := range map[string]map[string]any{
		"for somebody else on the account": {"person": "a_manager"},
		"for nobody it names":              {},
		"a new one, on their word":         {"person": "owner", "new_sign_in": true},
	} {
		if st, out := second(extra); st != 201 || strings.Contains(mustJSONString(out), "Deposits") {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	// Used as it's told: one yes, and nothing given again.
	st, out = e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_other", "person": "owner", "tools": deposit(func(m map[string]any) { m["name"] = "take_deposit_3" })}, nil, "k_setup")
	if st != 201 || out["status"] != StatusPending || strings.Contains(out["text"].(string), "paste") {
		t.Fatalf("on it: %d %v", st, out)
	}
}
