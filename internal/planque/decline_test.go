package planque

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/words"
)

func (e *env) sayNo(id, who string) (int, map[string]any) {
	e.t.Helper()
	return e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", nil, nil, who)
}

// ended holds a declined request to its end: failed, said to be declined, no tool of it in KIFF, no yes taken for it later.
func (e *env) endedByANo(id, digest string) {
	e.t.Helper()
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		e.t.Fatal(err)
	}
	if g.Status != StatusFailed || !strings.HasPrefix(g.Reason, "declined") || g.Declared || !g.HeldUntil.IsZero() {
		e.t.Fatalf("after the no: %s, %q, declared %v, held until %v", g.Status, g.Reason, g.Declared, g.HeldUntil)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]any{"digest": digest}, e.phone, ""); st == 200 {
		e.t.Fatalf("a yes was taken for a request already declined: %v", out)
	}
	if got := e.statusOf(id); got != StatusFailed {
		e.t.Fatalf("the late yes moved it to %s", got)
	}
	st, seen := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id, nil, nil, "s_owner")
	if st != 200 || seen["status"] != StatusFailed || seen["failed_cause"] != FailedDeclined || seen["status_words"] != "Declined" {
		e.t.Fatalf("a no is shown as: %d %v, %v, %v", st, seen["status"], seen["failed_cause"], seen["status_words"])
	}
}

// Invariant: only a person's no is said as a no
// Category: truth
// Refused: a request that broke or ran out, and one that's no longer failed, carry no cause and read as before
func TestOnlyANoIsSaidAsANo(t *testing.T) {
	for _, g := range []Grant{
		{Status: StatusFailed, Reason: "not approved in time: nobody signed the request within 7 days"},
		{Status: StatusPending, FailedCause: FailedDeclined},
		{Status: StatusConnected, FailedCause: FailedDeclined},
	} {
		if got := failedCauseOf(&g); got != "" || statusIn("en", &g) == words.DeclinedIn("en") {
			t.Errorf("%s, %q: cause %q, read as %q", g.Status, g.FailedCause, got, statusIn("en", &g))
		}
	}
	no := Grant{Status: StatusFailed, FailedCause: FailedDeclined}
	for _, lang := range words.Languages {
		if got := statusIn(lang, &no); got != words.DeclinedIn(lang) || got == words.Approve(lang).NotConnected || got == words.Approve(lang).Disconnected {
			t.Errorf("%s: a no reads %q", lang, got)
		}
	}
}

// Invariant: a no to a request ends it, and it's never said to be waiting afterwards
// Category: authority
// Attack: a declined request goes on waiting for seven days, and a later tap or signature connects it
// Refused: the request is failed at the no, whoever of the two says it, and no yes is taken for it
func TestANoEndsARequestNobodySignedInTo(t *testing.T) {
	for _, who := range []string{"s_owner", "k_setup"} {
		t.Run(who+", a sign-in", func(t *testing.T) {
			e := newEnv(t)
			e.enrol()
			e.people()
			id, digest := e.request()
			st, out := e.sayNo(id, who)
			if st != 200 || out["status"] != StatusFailed {
				t.Fatalf("the no: %d %v", st, out)
			}
			e.endedByANo(id, digest)
			if st, _ := e.sayNo(id, who); st != 409 {
				t.Fatalf("said again: %d", st)
			}
		})
		t.Run(who+", a key asked with no tools", func(t *testing.T) {
			e := newEnv(t)
			v := newRESTVendor(t)
			e.enrol()
			e.people()
			st, out := e.askAPIGrant(v, []map[string]any{}, nil)
			if st != 201 || out["declared"] == true {
				t.Fatalf("ask: %d %v", st, out)
			}
			id, digest := out["id"].(string), out["digest"].(string)
			if st, out := e.sayNo(id, who); st != 200 || out["status"] != StatusFailed {
				t.Fatalf("the no: %d %v", st, out)
			}
			if st, _ := e.giveKey(id, digest, v.key); st == 200 {
				t.Fatal("a key was taken for a declined request")
			}
			e.endedByANo(id, digest)
		})
		t.Run(who+", a sign-in page opened by a tap", func(t *testing.T) {
			e, f := newConnectorFixture(t)
			e.people()
			e.tappers()
			v := requestConnector(t, e)
			id, digest := v["id"].(string), v["digest"].(string)
			if st, out := e.tap(id, "open", "s_computer", map[string]any{"digest": digest}); st != 200 {
				t.Fatalf("open: %d %v", st, out)
			}
			opened, _ := e.s.loadGrant(context.Background(), tenant, id)
			if opened.Status != StatusApproved || opened.Connector == nil {
				t.Fatalf("the page wasn't opened: %s, %+v", opened.Status, opened.Connector)
			}
			if st, out := e.sayNo(id, who); st != 200 || out["status"] != StatusFailed {
				t.Fatalf("the no: %d %v", st, out)
			}
			if len(f.revoked) != 1 || f.revoked[0] != opened.Connector.Account {
				t.Fatalf("the page's connection stayed open at the provider: %v", f.revoked)
			}
			// The page, finished after the no, connects nothing.
			resp, err := e.client.Get(f.callback + "&connected_account_id=untrusted&status=ACTIVE")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if st, out := e.tap(id, "open", "s_computer", map[string]any{"digest": digest}); st == 200 {
				t.Fatalf("a tap opened a declined request: %v", out)
			}
			e.endedByANo(id, digest)
		})
	}
}

// A no to what waits beside a sign-in keeps the sign-in, said by the person too.
func TestAPersonsNoKeepsWhatWasThere(t *testing.T) {
	e := newEnv(t)
	kept := e.connectedRefunds()
	e.people()
	list := map[string]any{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+kept+"/tools", map[string]any{"tools": []any{list}}, nil, "k_setup"); st != 200 {
		t.Fatalf("add: %d %v", st, out)
	}
	if st, out := e.sayNo(kept, "s_owner"); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("the no to an addition: %d %v", st, out)
	}
	if _, had := e.kiff.Connection(tenant, "create_refund"); !had {
		t.Fatal("what it had left KIFF")
	}
	if _, added := e.kiff.Connection(tenant, "list_charges"); added {
		t.Fatal("what was declined stayed in KIFF")
	}
	// With nothing waiting, a no cuts nothing.
	if st, _ := e.sayNo(kept, "s_owner"); st != 409 || e.statusOf(kept) != StatusConnected {
		t.Fatalf("a no with nothing waiting: %d, %s", st, e.statusOf(kept))
	}

	e, f := newConnectorFixture(t)
	e.people()
	id := listConnector(t, e, f)
	setConnectorTools(t, e, id)
	// First tools that wait, in KIFF already or not yet.
	for _, declared := range []bool{true, false} {
		if !declared {
			setConnectorTools(t, e, id)
			g, _ := e.s.loadGrant(context.Background(), tenant, id)
			if err := e.s.undeclare(context.Background(), g); err != nil {
				t.Fatal(err)
			}
			if err := e.s.saveGrant(context.Background(), g); err != nil {
				t.Fatal(err)
			}
		}
		if st, out := e.sayNo(id, "s_owner"); st != 200 || out["status"] != StatusListed || out["signed_in"] != true {
			t.Fatalf("the no to first tools (declared %v): %d %v", declared, st, out)
		}
	}
	if len(f.revoked) != 0 {
		t.Fatalf("the sign-in was revoked: %v", f.revoked)
	}
}

// Invariant: a request is ended by who may say yes to it, or by the agent that asks for it
// Category: authority
// Attack: a viewer, an account's key, another agent, a taf's own session or another account's person ends somebody's request
// Refused: 401 or 403, and the request waits as before; one already signed for is never ended by a no
func TestANoIsAPersonsWhoMayConnect(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	e.people()
	e.tappers()
	id, digest := e.request()
	for who, want := range map[string]int{"": 401, "nobody": 401, "s_viewer": 403, "s_views": 403, "k_account": 403, "s_agent_manager": 403,
		"s_call": 403, "s_other_owner": 403, "s_elsewhere": 403, "k_other": 403} {
		if st, out := e.sayNo(id, who); st != want {
			t.Errorf("%q: %d %v, want %d", who, st, out, want)
		}
	}
	if st, _ := e.sayNo("gr_nothing", "s_owner"); st != 404 {
		t.Errorf("no such request: %d", st)
	}
	if got := e.statusOf(id); got != StatusPending {
		t.Fatalf("a refused no moved it to %s", got)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]any{"digest": digest}, e.phone, ""); st != 200 {
		t.Fatalf("the signature: %d %v", st, out)
	}
	if st, _ := e.sayNo(id, "s_owner"); st != 409 || e.statusOf(id) != StatusApproved {
		t.Fatalf("a no after a signature: %d, %s", st, e.statusOf(id))
	}
}

// The yes and the no at the same moment: one of them is kept, and the other is told.
func TestANoThatMeetsAYes(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	id, digest := e.request()
	late, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]any{"digest": digest}, e.phone, ""); st != 200 {
		t.Fatalf("the signature: %d %v", st, out)
	}
	if err := e.s.declineRequest(context.Background(), late); err == nil {
		t.Fatal("a no that read the request before its yes was written over it")
	}
	if got := e.statusOf(id); got != StatusApproved {
		t.Fatalf("the yes was lost: %s", got)
	}
}
