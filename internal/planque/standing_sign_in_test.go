package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/fakes"
)

// standing is a sign-in on the app's usual access that stands: made for one
// taf, by the account's owner, at an app that has scopes. The function asks
// for the reply, which writes, for another taf, and says whether that taf's
// connection took the sign-in up.
func standing(t *testing.T) (*env, *connectorFixture, *Grant, func(more map[string]any) (tookUp bool, out map[string]any)) {
	t.Helper()
	e, f := newConnectorFixture(t)
	f.replyScopes = []string{"desk.write"}
	first := connectConnector(t, e, f)
	if c := first.Request.Connector; !c.UsualAccess || c.AuthScheme != "OAUTH2" || c.AuthConfig != "ac_desk_demo" {
		t.Fatalf("the standing sign-in: %+v", c)
	}
	return e, f, first, func(more map[string]any) (bool, map[string]any) {
		t.Helper()
		body := map[string]any{"agent": "agt_writes", "agent_name": "Replies", "tools": []string{"DESK_DEMO_REPLY"}}
		for k, v := range more {
			body[k] = v
		}
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/catalog/connector:composio:desk_demo/grants", body, nil, "k_setup")
		v, _ := out["grant"].(map[string]any)
		if st != 201 || v == nil {
			t.Fatalf("asked for a taf that writes: %d %v", st, out)
		}
		if v["signed_in"] == true && v["status"] == StatusListed {
			return true, v
		}
		if v["status"] != StatusPending || v["signed_in"] == true {
			t.Fatalf("neither taken up nor asked anew: %v", v)
		}
		return false, v
	}
}

// 28 Dec, OneNote and Outlook: a person who was signed in there was asked to
// sign in once more for each taf that writes, at the very same page and for
// the very same access. A new sign-in that would be the one that stands
// brings nothing, so that one is taken up, and its card says so.
// Category: authority
// Attack: none; a second sign-in asked for access the first already has
// Refused: nothing: the taf still gets only the tools its person approves
func TestASignInThatStandsIsTakenUpForATafThatWrites(t *testing.T) {
	e, f, first, ask := standing(t)
	links, setUps := f.links, len(f.scopedMade)
	took, v := ask(nil)
	if !took {
		t.Fatalf("asked to sign in again: %v", v)
	}
	g, err := e.s.loadGrant(context.Background(), tenant, v["id"].(string))
	if err != nil || g.Request.Reuse != first.ID || g.Connector.Account != first.Connector.Account || len(g.Request.Tools) != 0 {
		t.Fatalf("the new connection: %+v, %v", g, err)
	}
	if f.links != links || len(f.scopedMade) != setUps {
		t.Errorf("a sign-in page was opened, or one was set up: %d and %v", f.links, f.scopedMade)
	}
	if text, _ := v["text"].(string); !strings.Contains(text, "with the sign-in you already have there: no second sign-in") {
		t.Errorf("the card doesn't say which sign-in: %q", text)
	} else if strings.Contains(text, "Replies") {
		// The taf is named by the card around this line, from where its name lives
		// now: a name stored here goes stale when the taf is renamed before its yes.
		t.Errorf("the signed line names the taf: %q", text)
	}
}

// What a new sign-in would still bring, or a sign-in that isn't this
// person's to use, is asked for as before.
// Category: authority
// Attack: a sign-in taken up for a taf that writes though it isn't the same one, isn't its person's, or was refused before
// Refused: a new sign-in is asked for
func TestASignInThatStandsIsLeftWhereItIsntTheSame(t *testing.T) {
	ctx := context.Background()
	change := func(t *testing.T, e *env, id string, with func(g *Grant)) {
		t.Helper()
		g, err := e.s.loadGrant(ctx, tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		with(g)
		if err := e.s.saveGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		set  func(t *testing.T, e *env, f *connectorFixture, first *Grant)
		more map[string]any
	}{
		"the app's sign-in was set up anew since": {set: func(t *testing.T, e *env, _ *connectorFixture, first *Grant) {
			change(t, e, first.ID, func(g *Grant) { g.Request.Connector.AuthConfig = "ac_before" })
		}},
		"a colleague's": {set: func(t *testing.T, e *env, _ *connectorFixture, first *Grant) {
			change(t, e, first.ID, func(g *Grant) { g.SignedInBy = "a_manager" })
		}, more: map[string]any{"person": "owner"}},
		"two accounts at the app": {set: func(t *testing.T, e *env, _ *connectorFixture, first *Grant) {
			other, bound := *first, *first.Connector
			other.ID, other.Connector, other.ver = "grt_other_account", &bound, 0
			other.Connector.Account = "another_account"
			if err := e.s.saveGrant(ctx, &other); err != nil {
				t.Fatal(err)
			}
		}},
		"refused before for too little access": {set: func(t *testing.T, e *env, _ *connectorFixture, first *Grant) {
			change(t, e, first.ID, func(g *Grant) { g.Connector.ScopesRefused = true })
		}},
		"granted less than the tool needs": {set: func(t *testing.T, e *env, _ *connectorFixture, first *Grant) {
			change(t, e, first.ID, func(g *Grant) { g.Connector.Granted = []string{"desk.read"} })
		}},
		"no longer active at the app": {set: func(_ *testing.T, _ *env, f *connectorFixture, _ *Grant) { f.accountStatus = "EXPIRED" }},
		"another one is wanted":       {more: map[string]any{"new_sign_in": true}},
	} {
		t.Run(name, func(t *testing.T) {
			e, f, first, ask := standing(t)
			if c.set != nil {
				c.set(t, e, f, first)
			}
			if took, v := ask(c.more); took {
				t.Errorf("taken up: %v", v)
			}
		})
	}
}

// The one refusal left: the app itself says that the sign-in has too little
// access, which its person may have left out there. The taf reads who refused
// it, which access lacks and where it's given, nothing is told as done, and
// that sign-in isn't taken up again.
// Category: truth
// Attack: a refused write told as done, or refused with no way on; the refused sign-in taken up by the next taf
// Refused: the words name the access and the way; the next taf is asked for a sign-in
func TestASignInWithTooLittleAccessSaysWhichAndWhere(t *testing.T) {
	e, f, first, ask := standing(t)
	f.executeBody = `{"data":{"http_error":"Forbidden","status_code":403},"successful":false,"error":"Insufficient permissions to perform this action."}`
	ctx := context.Background()
	held, _ := e.s.loadGrant(ctx, tenant, first.ID)
	args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_little"}`)
	permit := e.kiff.Mint(fakes.Permit{Audience: held.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: "op_little", Args: args})
	said := mustJSONString(e.s.call(ctx, held, "reply_ticket", args, permit))
	for _, want := range []string{`"isError":true`, "refused it (it answered 403)", "doesn't have the access", "(desk.write)", "Don't say it was done", "asks Coach to connect"} {
		if !strings.Contains(said, want) {
			t.Errorf("the refusal doesn't say %q: %s", want, said)
		}
	}
	if took, v := ask(nil); took {
		t.Errorf("the refused sign-in was taken up again: %v", v)
	}
	// The app names no access: none is made up.
	if got := tooLittleAccess("Desk", connector.Result{ByVendor: true, Status: 403}, connector.Tool{Name: "Reply"}); !strings.Contains(got, "the access that Reply needs. ") {
		t.Errorf("with no access named: %s", got)
	}
}
