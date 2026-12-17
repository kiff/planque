package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Invariant: the Eval's fake payments server, which KIFF names kiff-eval-payments and classes as Stripe's own server,
// answers the charge read cut as Stripe's is: the allow-listed fields alone, no receipt_url, payer's details or
// metadata, in its text, its structured content or the operation's record
// Category: data out
// Attack: KIFF's reviewed charge read on kiff-eval-payments lowers the lookup to a read on the word that planque cuts
// it, while planque cuts only Stripe's host and app, so the fake's receipt link goes to the model and its record
func TestTheEvalsChargeReadAnswersNoLink(t *testing.T) {
	for _, structured := range []bool{false, true} {
		e := newEnv(t)
		e.vendor.ChargeStructured = structured
		e.enrol()
		// The fake plays the Eval's payments server, not Stripe's.
		e.s.stripeAt = "https://stripe.invalid/mcp"
		was := evalPaymentsServer
		evalPaymentsServer = serverKey(e.vendor.MCPURL())
		e.s.ManagedTestTenants = map[string]bool{tenant: true}
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
			"tools": []any{chargeRead("charge_lookup")}}, nil, "k_setup")
		if st != 201 {
			evalPaymentsServer = was
			t.Fatalf("request: %d %v", st, out)
		}
		id := out["id"].(string)
		if st, out := e.approveAndSignIn(id, out["digest"].(string)); st != 200 {
			evalPaymentsServer = was
			t.Fatalf("confirm: %d %v", st, out)
		}
		g, err := e.s.loadGrant(context.Background(), tenant, id)
		if err != nil || g == nil || e.s.appSlug(g) != EvalPaymentsApp {
			evalPaymentsServer = was
			t.Fatalf("the grant isn't the Eval's payments app: %v", err)
		}
		e.kiff.Cards["k_taf"] = map[string]int64{"charge_lookup": 0}
		res, err := e.kiff.Call(context.Background(), "k_taf", "charge_lookup", map[string]any{"charge": "ch_1"})
		evalPaymentsServer = was
		if err != nil || res.Decision != "allowed" {
			t.Fatalf("structured %v: call: %+v %v", structured, res, err)
		}
		got := string(res.Result)
		for _, leak := range []string{"receipt", "pay.stripe.com", "customer@example.com", "A Customer", "4242", "metadata", "secret", "billing_details"} {
			if strings.Contains(got, leak) {
				t.Fatalf("structured %v: the answer carries %q: %s", structured, leak, got)
			}
		}
		for _, want := range []string{`"currency":"eur"`, `"amount_captured":100000`, `"disputed":false`, `"id":"ch_1"`} {
			if !strings.Contains(strings.ReplaceAll(got, " ", ""), want) {
				t.Fatalf("structured %v: the answer lacks %s, which KIFF's refund case reads: %s", structured, want, got)
			}
		}
		items, err := e.kv.Query(context.Background(), tenantPK(tenant), "")
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if strings.Contains(string(it.Doc), "pay.stripe.com") || strings.Contains(string(it.Doc), "customer@example.com") {
				t.Fatalf("structured %v: a record keeps the charge's link or payer: %s", structured, it.SK)
			}
		}
	}
}

// Invariant: the charge read is the cut one on the Eval's payments grant (a test account's sign-in to the fake's own
// /mcp) as on Stripe's, and only there: the same server from another account, or another server, isn't
// Category: data out
// Attack: the cut reaches past the Eval's own grant, or misses it while KIFF classes the fake's charge read a read
func TestTheEvalsChargeReadIsCut(t *testing.T) {
	const fake = "https://vendor.example/mcp"
	was := evalPaymentsServer
	evalPaymentsServer = serverKey(fake)
	t.Cleanup(func() { evalPaymentsServer = was })
	s := &Server{ManagedTestTenants: map[string]bool{"ten_test": true}}
	charge := json.RawMessage(`{"stripe_api_operation_id":"GetChargesCharge"}`)
	for _, c := range []struct {
		name string
		g    *Grant
		tool string
		args json.RawMessage
		want bool
	}{
		{"the Eval's charge read", &Grant{Tenant: "ten_test", Request: Request{Server: fake}}, stripeRead, charge, true},
		{"in lower case", &Grant{Tenant: "ten_test", Request: Request{Server: fake}}, stripeRead, json.RawMessage(`{"stripe_api_operation_id":"getchargescharge"}`), true},
		{"the Eval's refunds read", &Grant{Tenant: "ten_test", Request: Request{Server: fake}}, stripeRead, json.RawMessage(`{"stripe_api_operation_id":"GetRefunds"}`), false},
		{"another account", &Grant{Tenant: "ten_other", Request: Request{Server: fake}}, stripeRead, charge, false},
		{"another server", &Grant{Tenant: "ten_test", Request: Request{Server: "https://evil.test/mcp"}}, stripeRead, charge, false},
	} {
		if got := s.stripeChargeCall(c.g, c.tool, c.args); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
