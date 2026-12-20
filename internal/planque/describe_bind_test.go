package planque

import (
	"context"
	"strings"
	"testing"
)

// The charge read as the setup benchmark's task 06 asked it, before or after the sign-in, with its charge at path.
func readCharge(path string) map[string]any {
	return map[string]any{"tool": stripeRead, "name": "read_charge", "title": "Read one charge", "read_only": true,
		"fixed_arguments": map[string]any{stripeOperation: stripeGetCharge},
		"arguments":       map[string]any{"charge": map[string]any{"path": path, "type": "string", "required": true}}}
}

// Task 06's builder path (run 50644860398): the owner signs in first, and Coach then adds its reads to that grant. The
// read is checked there, through the sign-in, with the app's own describing tool, which the owner hasn't approved: its
// charge at parameters.charge is refused before the owner sees anything, naming id, as the app describes it; at
// parameters.id it's taken.
func TestTheBuilderPathChecksTheChargeReadThroughItsSignIn(t *testing.T) {
	e := livePayments(t)
	acct := "/v1/accounts/" + tenant + "/grants/" + e.listedGrant()
	st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{readCharge("parameters.charge")}}, nil, "k_setup")
	if msg, _ := out["error"].(string); st != 400 || !strings.Contains(msg, "GetChargesCharge takes no field charge: stripe_api_details lists expand, id; each goes at parameters.<field>, as parameters.id") {
		t.Fatalf("06's read: %d %v", st, out)
	}
	if st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{readCharge("parameters.id")}}, nil, "k_setup"); st != 200 {
		t.Fatalf("the read at its own field: %d %v", st, out)
	}
}

// A read asked before any sign-in has no connection to read its fields through: it's taken, unmarked, and its first
// call checks it through the sign-in. A wrong field is refused there, naming the one to use, and nothing is sent; an
// operation the app's describing tool doesn't describe is refused the same way. The Card stays as signed.
func TestAReadAskedBeforeTheSignInIsCheckedAtItsFirstCall(t *testing.T) {
	for name, c := range map[string]struct {
		read map[string]any
		want string
	}{
		"a wrong field": {readCharge("parameters.charge"), "GetChargesCharge takes no field charge: stripe_api_details lists expand, id"},
		"an operation it doesn't describe": {map[string]any{"tool": stripeRead, "name": "read_charge", "title": "Read payouts", "read_only": true,
			"fixed_arguments": map[string]any{stripeOperation: "GetPayoutsPayout"},
			"arguments":       map[string]any{"charge": map[string]any{"path": "parameters.id", "type": "string", "required": true}}},
			"its fields couldn't be read with the app's own stripe_api_details"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.enrol()
			st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
				"tools": []any{c.read}}, nil, "k_setup")
			if st != 201 {
				t.Fatalf("asked before the sign-in, taken: %d %v", st, out)
			}
			if st, out := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 {
				t.Fatalf("confirm: %d %v", st, out)
			}
			e.kiff.Cards["k_taf"] = map[string]int64{"read_charge": 0}
			reads := len(e.vendor.Reads)
			res, err := e.kiff.Call(context.Background(), "k_taf", "read_charge", map[string]any{"charge": "ch_1"})
			if err != nil {
				t.Fatal(err)
			}
			if got := string(res.Result); !strings.Contains(got, CodeDefinitionInvalid) || !strings.Contains(got, c.want) || !strings.Contains(got, `"sent":false`) ||
				(name == "a wrong field" && !strings.Contains(got, "as parameters.id. Nothing was sent")) {
				t.Fatalf("its first call: %+v %s", res, got)
			}
			for _, r := range e.vendor.Reads[reads:] {
				if r.Tool == stripeRead {
					t.Fatalf("sent to the vendor: %v", r.Args)
				}
			}
		})
	}
}
