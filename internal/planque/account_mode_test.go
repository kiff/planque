package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// modeReads is how often planque asked the vendor for the sign-in's accounts.
func (e *env) modeReads() int {
	n := 0
	for _, r := range e.vendor.Reads {
		if r.Tool == stripeAccountsTool {
			n++
		}
	}
	return n
}

// pinnedMode is the livemode each narrowed tool of a waiting request is pinned to.
func (e *env) pinnedMode(id string) (modes []string) {
	e.t.Helper()
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, t := range g.Request.Tools {
		if _, _, _, ok := narrowedTo(t); ok {
			modes = append(modes, string(t.Fixed[stripeLivemode]))
		}
	}
	return modes
}

// Whether a sign-in is a test one is planque's to know, and nobody's to be asked. A connection from before its mode was kept
// has it read once, by planque, through the sign-in, and kept, also when the request that needed it is refused. Coach had asked
// a person "test payments or real ones?" after a look failed for want of it.
func TestASignInsModeIsReadOnceAndAskedOfNobody(t *testing.T) {
	for _, live := range []bool{false, true} {
		t.Run(fmt.Sprint("live ", live), func(t *testing.T) {
			e := newEnv(t)
			e.vendor.LiveMode = live
			id := e.detailsGrant()
			if g, _ := e.s.loadGrant(context.Background(), tenant, id); g.AccountLive != nil || e.modeReads() != 0 {
				t.Fatalf("this sign-in is to be one whose mode nobody kept: %v, %d reads", g.AccountLive, e.modeReads())
			}
			ask := func(tools []any) (int, map[string]any) {
				return e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_refunds", "agent_name": "Refunds", "tools": tools}, nil, "k_setup")
			}
			// The first request is refused for a field. What was read is kept all the same.
			if st, out := ask(aRefund("payment")); st != 400 || strings.Contains(fmt.Sprint(out["error"]), "mode") {
				t.Fatalf("a wrong field: %d %v", st, out)
			}
			if g, _ := e.s.loadGrant(context.Background(), tenant, id); g.AccountLive == nil || *g.AccountLive != live || e.modeReads() != 1 {
				t.Fatalf("the mode isn't kept: %v, %d reads", g.AccountLive, e.modeReads())
			}
			st, out := ask(aRefund("charge"))
			if st != 201 {
				t.Fatalf("put right: %d %v", st, out)
			}
			if got := strings.Join(e.pinnedMode(out["id"].(string)), " "); got != fmt.Sprintf("%t %t", live, live) {
				t.Errorf("its tools act in %q", got)
			}
			if want := map[bool]string{false: "test", true: "live"}[live]; out["mode"] != want {
				t.Errorf("the request says %v, not %s", out["mode"], want)
			}
			if e.modeReads() != 1 {
				t.Errorf("read %d times", e.modeReads())
			}
			// The asker's word for it is never taken.
			tools := aRefund("charge")
			for _, tool := range tools {
				tool.(map[string]any)["fixed_arguments"].(map[string]any)[stripeLivemode] = !live
			}
			st, out = ask(tools)
			if st != 400 || strings.Count(fmt.Sprint(out["error"]), "names another mode than this connection's") != len(tools) {
				t.Errorf("the other mode: %d %v", st, out)
			}
		})
	}
}

// A mode that can't be read is never guessed: nothing is asked, whatever the request says of it, and the next time it's read.
func TestAModeThatCantBeReadIsNeverGuessed(t *testing.T) {
	e := newEnv(t)
	id := e.detailsGrant()
	at := "/v1/accounts/" + tenant + "/grants/" + id + "/tools"
	tools := aRefund("charge")
	tools[0].(map[string]any)["fixed_arguments"].(map[string]any)[stripeLivemode] = false
	e.vendor.Answers = func(tool string) (any, string) {
		if tool == stripeAccountsTool {
			return nil, "try later"
		}
		return nil, ""
	}
	st, out := e.do("POST", at, map[string]any{"tools": tools}, nil, "k_setup")
	saidOnce(t, st, out, "couldn't be read from")
	e.vendor.Answers = nil
	if st, out := e.do("POST", at, map[string]any{"tools": tools}, nil, "k_setup"); st != 200 {
		t.Fatalf("read the next time: %d %v", st, out)
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id, nil, nil, "k_setup"); st != 200 || out["mode"] != "test" {
		t.Fatalf("what its connection says: %d %v", st, out["mode"])
	}
}

// Whoever chooses a connection's tools reads its mode with them, before anything is asked.
func TestACatalogSaysTheAccountsMode(t *testing.T) {
	e := newEnv(t)
	id := e.listedGrant()
	for range 2 {
		if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id+"/catalog", nil, nil, "k_setup"); st != 200 || out["mode"] != "test" || e.modeReads() != 1 {
			t.Fatalf("%d %v, %d reads", st, out["mode"], e.modeReads())
		}
	}
}

// A call acts in the connection's own mode, as in its own account: one that names the other is refused, one that names none
// takes it, and where it isn't known a call goes as its person signed it.
func TestACallActsInTheConnectionsMode(t *testing.T) {
	live := true
	g := &Grant{Account: "acct_one", AccountLive: &live}
	for given, sent := range map[string]string{``: "true", `,"livemode":true`: "true", `,"livemode":false`: "", `,"livemode":null`: "", `,"livemode":"true"`: ""} {
		out, code, why := callAccount(g, stripeWrite, json.RawMessage(`{"stripe_api_operation_id":"PostRefunds"`+given+`}`))
		var in map[string]json.RawMessage
		_ = json.Unmarshal(out, &in)
		if string(in[stripeLivemode]) != sent || (sent == "") != (code == CodeArgumentsRefused && strings.Contains(why, "which is live")) {
			t.Errorf("%q: %s %q %q", given, out, code, why)
		}
	}
	for given, sent := range map[string]string{``: "", `,"livemode":false`: "false"} {
		out, _, why := callAccount(&Grant{Account: "acct_one"}, stripeWrite, json.RawMessage(`{"stripe_api_operation_id":"PostRefunds"`+given+`}`))
		var in map[string]json.RawMessage
		_ = json.Unmarshal(out, &in)
		if why != "" || string(in[stripeLivemode]) != sent {
			t.Errorf("not known, %q: %s %q", given, out, why)
		}
	}
}
