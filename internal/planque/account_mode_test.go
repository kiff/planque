package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/kiff"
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
	for _, tool := range tools {
		tool.(map[string]any)["fixed_arguments"].(map[string]any)[stripeLivemode] = false
	}
	for how, answer := range map[string]func() (any, string){
		"the vendor refuses the look": func() (any, string) { return nil, "try later" },
		"it lists another account": func() (any, string) {
			return toolResult(`{"accounts":[{"stripe_context":"acct_other","livemode":true}]}`, false), ""
		},
		"it lists it as both": func() (any, string) {
			one := `{"stripe_context":"` + e.vendor.Account + `","livemode":`
			return toolResult(`{"accounts":[`+one+`false},`+one+`true}]}`, false), ""
		},
		"it lists no mode": func() (any, string) {
			return toolResult(`{"accounts":[{"stripe_context":"`+e.vendor.Account+`"}]}`, false), ""
		},
	} {
		e.vendor.Answers = func(tool string) (any, string) {
			if tool == stripeAccountsTool {
				return answer()
			}
			return nil, ""
		}
		st, out := e.do("POST", at, map[string]any{"tools": tools}, nil, "k_setup")
		saidOnce(t, st, out, "couldn't be read from")
		if t.Failed() {
			t.Fatal(how)
		}
	}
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
		out, code, _, why := callAccount(g, stripeWrite, json.RawMessage(`{"stripe_api_operation_id":"PostRefunds"`+given+`}`))
		var in map[string]json.RawMessage
		_ = json.Unmarshal(out, &in)
		if string(in[stripeLivemode]) != sent || (sent == "") != (code == CodeArgumentsRefused && strings.Contains(why, "which is live")) {
			t.Errorf("%q: %s %q %q", given, out, code, why)
		}
	}
	for given, sent := range map[string]string{``: "", `,"livemode":false`: "false"} {
		out, _, _, why := callAccount(&Grant{Account: "acct_one"}, stripeWrite, json.RawMessage(`{"stripe_api_operation_id":"PostRefunds"`+given+`}`))
		var in map[string]json.RawMessage
		_ = json.Unmarshal(out, &in)
		if why != "" || string(in[stripeLivemode]) != sent {
			t.Errorf("not known, %q: %s %q", given, out, why)
		}
	}
}

// A tool signed before its mode was pinned goes on working: at its next call the mode is read, sent and kept, once.
func TestAToolSignedBeforeTheModeWasPinnedIsSentWithIt(t *testing.T) {
	e := newEnv(t)
	look := aRefund("charge")[0].(map[string]any)
	id, out := e.addToDetails(look)
	e.approveAddition(id, out)
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	g.AccountLive = nil
	for i := range g.Tools {
		delete(g.Tools[i].Fixed, stripeLivemode)
	}
	if err := e.s.saveGrant(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"read_charge": 0}
	before := e.modeReads()
	for range 2 {
		sent := len(e.vendor.Reads)
		if res, err := e.kiff.Call(context.Background(), "k_taf", "read_charge", map[string]any{"id": "ch_1"}); err != nil || res.Decision != "allowed" {
			t.Fatalf("%+v %v", res, err)
		}
		last := e.vendor.Reads[len(e.vendor.Reads)-1]
		if len(e.vendor.Reads) == sent || last.Tool != stripeRead || last.Args[stripeLivemode] != false {
			t.Fatalf("the vendor got %+v", last)
		}
	}
	if n := e.modeReads() - before; n != 1 {
		t.Errorf("read %d times", n)
	}
}

// Invariant: a call that acts in an account is sent in the mode its account was read to have, never in one a request named
// Category: authority
// Attack: a refund's request fixes test mode itself, nobody could read whether the account is a test one, and its first call goes
// out as a test one, on an account that may move real money
// Refused: while the mode is unread the call isn't sent; once it's read, a test account's goes, once, and a live one's never as a test
func TestAFirstCallWaitsForItsAccountsMode(t *testing.T) {
	for _, live := range []bool{false, true} {
		e := newEnv(t)
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": e.detailsGrant(), "agent": "agt_refunds", "agent_name": "Refunds", "tools": aRefund("charge")}, nil, "k_setup")
		if st != 201 {
			t.Fatalf("asked: %d %v", st, out)
		}
		id := out["id"].(string)
		if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, ""); st != 200 {
			t.Fatalf("approved: %d %v", st, out)
		}
		e.kiff.Keys["k_refunds"] = kiff.Me{APIKey: true, TenantID: tenant, AgentID: "agt_refunds"}
		e.kiff.Cards["k_refunds"] = map[string]int64{"refund_payment": 5000}
		// As the reviewed refund is left by its request: test mode fixed, its fields unchecked, its account's mode unread.
		unread := func(account string) {
			t.Helper()
			g, err := e.s.loadGrant(t.Context(), tenant, id)
			if err != nil {
				t.Fatal(err)
			}
			g.Account, g.AccountLive = account, nil
			for i := range g.Tools {
				g.Tools[i].FieldsChecked = false
				g.Tools[i].Fixed[stripeLivemode] = json.RawMessage(`false`)
			}
			if err := e.s.saveGrant(t.Context(), g); err != nil {
				t.Fatal(err)
			}
		}
		// refund makes one, and says what was answered and how many the vendor got by it.
		refund := func() (string, int) {
			t.Helper()
			count := func() (n int) {
				calls, err := e.vendor.CallsSoFar(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range calls {
					if c.Tool == stripeWrite {
						n++
					}
				}
				return n
			}
			before := count()
			res, err := e.kiff.Call(t.Context(), "k_refunds", "refund_payment", map[string]any{"charge": "ch_1", "amount": 300})
			return fmt.Sprintf("%s %v", res.Result, err), count() - before
		}
		unread(e.vendor.Account)
		e.vendor.Answers = func(tool string) (any, string) {
			if tool == stripeAccountsTool {
				return nil, "try later"
			}
			return nil, ""
		}
		if said, sent := refund(); sent != 0 || !strings.Contains(said, "couldn't be read from") {
			t.Fatalf("unread: %d sent, %s", sent, said)
		}
		e.vendor.Answers = func(tool string) (any, string) {
			if tool == stripeAccountsTool {
				return toolResult(`{"accounts":[{"stripe_context":"`+e.vendor.Account+`","livemode":`+fmt.Sprint(live)+`}]}`, false), ""
			}
			return nil, ""
		}
		want := 1
		if live {
			want = 0
		}
		if said, sent := refund(); sent != want || live != strings.Contains(said, "another mode than this connection's, which is live") {
			t.Fatalf("read, live %v: %d sent, %s", live, sent, said)
		}
		// With no account at all it's the sign-in that has to be done again, and the call says so.
		unread("")
		if said, sent := refund(); sent != 0 || !strings.Contains(said, "signs in again") {
			t.Fatalf("no account: %d sent, %s", sent, said)
		}
	}
}
