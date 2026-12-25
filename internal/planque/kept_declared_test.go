package planque

import (
	"strings"
	"testing"
	"time"
)

// onAKey connects an app by its person's key, for a first taf.
func onAKey(t *testing.T) (*env, *restVendor, string) {
	t.Helper()
	e, v := stripeShop(t)
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+refundDesc, 1)
	st, out := e.askAPIGrant(v, deposit(nil), nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.giveKey(id, out["digest"].(string), v.key); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("key: %d %v", st, out)
	}
	return e, v, id
}

// again asks for tools on a connection that's there, for another taf.
func (e *env) again(id string, tools []map[string]any) (int, map[string]any) {
	return e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_next", "agent_name": "Next", "tools": tools}, nil, "k_setup")
}

// The tools of the next job on a key or a sign-in that's kept are in KIFF before the yes, as a new key's are: with a change
// among them, or a look alone. So the taf's Card is drafted over them, and the request says which connection that Card names.
// None is usable by it: a call reaches nobody until the yes, and the same registration serves it after.
func TestTheNextJobsToolsAreInKIFFBeforeTheYes(t *testing.T) {
	look := []map[string]any{{"tool": "GetChargesCharge", "name": "read_charge", "title": "Read a payment", "read_only": true}}
	for name, c := range map[string]struct {
		joined func(*testing.T) (*env, string, func() int)
		tools  []map[string]any
		names  []string
		call   string
		args   map[string]any
	}{
		"a key, a change among them": {tools: refundsOnAKey(), names: []string{"read_charge", "refund_payment"}, call: "read_charge", args: map[string]any{"charge": "ch_1"}},
		"a key, a look alone":        {tools: look, names: []string{"read_charge"}, call: "read_charge", args: map[string]any{"charge": "ch_1"}},
		"a sign-in": {
			joined: func(t *testing.T) (*env, string, func() int) {
				e := newEnv(t)
				return e, e.connect().ID, func() int { calls, _ := e.vendor.CallsSoFar(t.Context()); return len(calls) }
			},
			tools: []map[string]any{{"tool": "list_charges", "title": "List charges b", "name": "list_charges_b", "read_only": true}},
			names: []string{"list_charges_b"}, call: "list_charges_b", args: map[string]any{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if c.joined == nil {
				c.joined = func(t *testing.T) (*env, string, func() int) {
					e, v, id := onAKey(t)
					return e, id, func() int { return len(v.seen()) }
				}
			}
			e, first, heard := c.joined(t)
			st, out := e.again(first, c.tools)
			if st != 201 || out["status"] != StatusPending || out["declared"] != true || out["job_connection"] == nil {
				t.Fatalf("ask: %d %v", st, out)
			}
			id, was := out["id"].(string), map[string]string{}
			for _, n := range c.names {
				conn, ok := e.kiff.Connection(tenant, n)
				if !ok {
					t.Fatalf("%s isn't in KIFF before the yes", n)
				}
				was[n] = conn.Credential
			}
			e.kiff.Cards["k_taf"][c.call] = 0
			before := heard()
			res, err := e.kiff.Call(t.Context(), "k_taf", c.call, c.args)
			if err != nil || res.Decision != "allowed" {
				t.Fatalf("%+v %v", res, err)
			}
			if text, isErr := resultText(t, res.Result); !isErr || !strings.Contains(text, "waits for the owner's approval") || heard() != before {
				t.Fatalf("a call before the yes: %s, the app heard %d, was %d", text, heard(), before)
			}
			_, out = e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id, nil, nil, "k_setup")
			if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, ""); st != 200 || out["status"] != StatusConnected || out["declared"] == true {
				t.Fatalf("the yes: %d %v", st, out)
			}
			for n, cred := range was {
				if conn, ok := e.kiff.Connection(tenant, n); !ok || conn.Credential != cred {
					t.Errorf("%s was registered again, or went, at the yes", n)
				}
			}
			res, _ = e.kiff.Call(t.Context(), "k_taf", c.call, c.args)
			if text, isErr := resultText(t, res.Result); isErr {
				t.Errorf("a call after the yes: %s", text)
			}
		})
	}
}

// A next job that ends before its yes leaves nothing in KIFF, and the key or sign-in stays with the taf that has it: a no, a
// week with no answer, its cancelling and its taf's end. One nobody answered had no last day, and would have kept its tools there.
func TestANextJobThatEndsLeavesNothingInKIFF(t *testing.T) {
	for _, how := range []string{"a no", "a week", "cancelled", "its taf's end"} {
		t.Run(how, func(t *testing.T) {
			e, _, first := onAKey(t)
			e.manager()
			had := len(e.kiff.Connections(tenant))
			st, out := e.again(first, refundsOnAKey())
			if st != 201 || len(e.kiff.Connections(tenant)) != had+2 {
				t.Fatalf("ask: %d %v, in KIFF %v", st, out, e.kiff.Connections(tenant))
			}
			id, want := out["id"].(string), StatusFailed
			switch how {
			case "a no":
				st, out = e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", nil, nil, "k_setup")
			case "a week":
				e.at(pendingTTL - time.Minute)
				if n, err := e.s.Sweep(t.Context()); err != nil || n != 0 || e.statusOf(id) != StatusPending {
					t.Fatalf("before its week: %d %v, %s", n, err, e.statusOf(id))
				}
				e.at(pendingTTL + time.Minute)
				if n, err := e.s.Sweep(t.Context()); err != nil || n != 1 {
					t.Fatalf("sweep: %d %v", n, err)
				}
			case "cancelled":
				want = StatusDisconnected
				st, out = e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+id, nil, e.phone, "")
			case "its taf's end":
				want = StatusDisconnected
				st, out = e.end("agt_next", "s_manager", "")
			}
			if st >= 300 {
				t.Fatalf("%d %v", st, out)
			}
			if got := e.statusOf(id); got != want || len(e.kiff.Connections(tenant)) != had {
				t.Errorf("it's %s, want %s; in KIFF %v", got, want, e.kiff.Connections(tenant))
			}
			if e.statusOf(first) != StatusConnected || !mustHave(mustQuery(t, e), skToken(first)) {
				t.Errorf("the first taf's key went with it")
			}

		})
	}
}

// Where the taf whose key it was has gone meanwhile, the request that ends is the last on that key, and the key goes with it.
func TestAKeyKeptForARequestGoesWithIt(t *testing.T) {
	for _, how := range []string{"a no", "a week"} {
		t.Run(how, func(t *testing.T) {
			e, _, first := onAKey(t)
			st, out := e.again(first, refundsOnAKey())
			if st != 201 {
				t.Fatalf("ask: %d %v", st, out)
			}
			id := out["id"].(string)
			if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+first, nil, e.phone, ""); st != 200 || !mustHave(mustQuery(t, e), skToken(first)) {
				t.Fatalf("the first disconnected: %d %v", st, out)
			}
			if how == "a no" {
				if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", nil, nil, "k_setup"); st != 200 {
					t.Fatalf("a no: %d %v", st, out)
				}
			} else {
				e.at(pendingTTL + time.Minute)
				if _, err := e.s.Sweep(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if e.statusOf(id) != StatusFailed || mustHave(mustQuery(t, e), skToken(first)) {
				t.Errorf("it's %s, and the key is still kept: %v", e.statusOf(id), mustHave(mustQuery(t, e), skToken(first)))
			}
		})
	}
}

// What KIFF won't take is said at the request on a kept key too, before anybody is asked, and the request ends there.
func TestANextJobKIFFRefusesIsRefusedWhenAsked(t *testing.T) {
	e, _, first := onAKey(t)
	had := len(e.kiff.Connections(tenant))
	e.kiff.RefuseConnect = map[string]string{"refund_payment": "resource_argument must be a string argument of the tool"}
	st, out := e.again(first, refundsOnAKey())
	if st != 400 || !strings.Contains(mustJSONString(out), "KIFF won't take refund_payment") || len(e.kiff.Connections(tenant)) != had {
		t.Fatalf("%d %v, in KIFF %v", st, out, e.kiff.Connections(tenant))
	}
	if id, _ := out["grant"].(string); e.statusOf(id) != StatusFailed || e.statusOf(first) != StatusConnected {
		t.Errorf("the request is %s, the first %s", e.statusOf(id), e.statusOf(first))
	}
}

// A next job asked for again takes the place of the one before it, as on a new key: one request waits, its tools alone are in
// KIFF, and the key stays with the taf that has it.
func TestANextJobAskedAgainReplacesTheOneBefore(t *testing.T) {
	e, _, first := onAKey(t)
	g, err := e.s.loadGrant(t.Context(), tenant, first)
	if err != nil {
		t.Fatal(err)
	}
	e.s.ServerApps = map[string]string{g.Request.Server: "connector:composio:payments"}
	had := len(e.kiff.Connections(tenant))
	var ids []string
	for range 2 {
		st, out := e.again(first, refundsOnAKey())
		if st != 201 || out["declared"] != true {
			t.Fatalf("ask: %d %v", st, out)
		}
		ids = append(ids, out["id"].(string))
	}
	if e.statusOf(ids[0]) != StatusDisconnected || e.statusOf(ids[1]) != StatusPending || len(e.kiff.Connections(tenant)) != had+2 {
		t.Errorf("the one before is %s, the newest %s; in KIFF %v", e.statusOf(ids[0]), e.statusOf(ids[1]), e.kiff.Connections(tenant))
	}
	if e.statusOf(first) != StatusConnected || !mustHave(mustQuery(t, e), skToken(first)) {
		t.Errorf("the first taf's key went with it")
	}
}

// A managed app's sign-in used again is listed first, and holds it for its day: its tools, declined, leave it listed, for others.
func TestAManagedSignInUsedAgainIsListedAgainAfterANo(t *testing.T) {
	e, f := newConnectorFixture(t)
	first := connectConnector(t, e, f)
	st, out := e.again(first.ID, []map[string]any{})
	if st != 201 || out["status"] != StatusListed {
		t.Fatalf("reuse: %d %v", st, out)
	}
	id := out["id"].(string)
	setConnectorTools(t, e, id)
	if st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", nil, nil, "k_setup"); st != 200 || out["status"] != StatusListed || out["signed_in"] != true {
		t.Errorf("a no to its tools: %d %v", st, out)
	}
}
