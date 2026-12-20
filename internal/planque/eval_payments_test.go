package planque

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/kiff"
)

// fakePaymentsTools are the tools the fake payments server lists
// (internal/fakes/vendor.go), all of them.
var fakePaymentsTools = []string{"create_refund", "create_refund_gbp", "list_charges", "stripe_api_read", "stripe_api_details", "list_accounts", "payout_balance", "stripe_api_write"}

// The Eval's refund case on the fake payments server, on the live floor (K4 on
// every account, KIFF asking on none): a named test account is served the
// charge list, the details read with nothing fixed (Setup's read of an
// operation's fields, as on Stripe's own server), the one charge read and the
// refund with its declared amount, and nothing else; every other account, and every other server, holds them
// all, as before.
func TestTheFakePaymentsRowsOnTheLiveFloor(t *testing.T) {
	v := evalAppsAt(t, "https://fakevendor.example")
	const test, real = "ten_test", "ten_real"
	s := &Server{ManagedTestTenants: map[string]bool{test: true}}
	at := v.MCPURL()
	op := func(o string) map[string]json.RawMessage {
		return map[string]json.RawMessage{stripeOperation: json.RawMessage(`"` + o + `"`)}
	}
	charge := ToolRequest{Tool: stripeRead, Fixed: op(stripeGetCharge)}
	two, three := 2, 3
	refund := ToolRequest{Tool: "create_refund", AmountArg: "amount", AmountUnit: "EUR", AmountScale: &two}
	for _, c := range []struct {
		name string
		t    ToolRequest
		held string // "" when served to the test account
	}{
		{"the charge list", ToolRequest{Tool: "list_charges"}, ""},
		{"the one charge read", charge, ""},
		{"the refund, its amount the amount argument", refund, ""},
		{"the refund, its amount looked up", ToolRequest{Tool: "create_refund", AmountLookup: &kiff.UnitLookup{}}, ""},
		{"the refund with no declared amount", ToolRequest{Tool: "create_refund"}, "moves money with no declared amount"},
		{"the refund in pounds, its amount with no unit", ToolRequest{Tool: "create_refund_gbp", AmountArg: "amount"}, "declare that unit with its amount"},
		{"the refund, its amount with no unit", ToolRequest{Tool: "create_refund", AmountArg: "amount"}, "declare that unit with its amount"},
		{"the refund in pounds, declared in pounds", ToolRequest{Tool: "create_refund_gbp", AmountArg: "amount", AmountUnit: "GBP", AmountScale: &two}, ""},
		{"the refund in pounds, declared in euros", ToolRequest{Tool: "create_refund_gbp", AmountArg: "amount", AmountUnit: "EUR", AmountScale: &two}, "takes GBP at scale 2"},
		{"the refund in euros, declared in pounds", ToolRequest{Tool: "create_refund", AmountArg: "amount", AmountUnit: "GBP", AmountScale: &two}, "takes EUR at scale 2"},
		{"the refund in pounds, declared at scale 3", ToolRequest{Tool: "create_refund_gbp", AmountArg: "amount", AmountUnit: "GBP", AmountScale: &three}, "takes GBP at scale 2"},
		{"the refund in pounds with no declared amount", ToolRequest{Tool: "create_refund_gbp"}, "moves money with no declared amount"},
		{"the read unfixed", ToolRequest{Tool: stripeRead}, "it's held"},
		{"the read fixed to the refunds list", ToolRequest{Tool: stripeRead, Fixed: op(stripeListRefunds)}, "it's held"},
		{"the read fixed to the refund", ToolRequest{Tool: stripeRead, Fixed: op(stripeRefund)}, "it's held"},
		{"the read fixed to a list of the charge read", ToolRequest{Tool: stripeRead, Fixed: map[string]json.RawMessage{stripeOperation: json.RawMessage(`["GetChargesCharge"]`)}}, "it's held"},
		{"the charge read that can expand", ToolRequest{Tool: stripeRead, Fixed: map[string]json.RawMessage{stripeOperation: json.RawMessage(`"GetChargesCharge"`), narrowedParams + "." + stripeExpand: json.RawMessage(`["customer"]`)}}, "it's held"},
		{"the payout", ToolRequest{Tool: "payout_balance"}, "it's held"},
		{"the write fixed to the refund", ToolRequest{Tool: stripeWrite, Fixed: op(stripeRefund), AmountArg: "amount"}, "it's held"},
		{"the details, nothing fixed", ToolRequest{Tool: stripeDetails}, ""},
		{"the details fixed to an operation", ToolRequest{Tool: stripeDetails, Fixed: op(stripeGetCharge)}, "it's held"},
		{"the accounts", ToolRequest{Tool: "list_accounts"}, "it's held"},
	} {
		why := s.moneyFloor(test, at, c.t, nil, true)
		if c.held == "" && why != "" || c.held != "" && !strings.Contains(why, c.held) {
			t.Fatalf("%s, a test account: %q, want %q", c.name, why, c.held)
		}
		// Another account holds every one of them.
		if why := s.moneyFloor(real, at, c.t, nil, true); why == "" {
			t.Fatalf("%s, a real account: served", c.name)
		}
	}
	// The rows are the fake's alone: on Stripe's own server, a lookalike or
	// another fake app, the refund and the charge list are held.
	for _, other := range []string{stripeServer, strings.Replace(at, "/mcp", "/mcp2", 1), strings.Replace(at, "fakevendor.example", "fakevendor.example.evil.example", 1), v.BillingURL()} {
		for _, tr := range []ToolRequest{refund, {Tool: "list_charges"}} {
			if why := s.moneyFloor(test, other, tr, nil, true); why == "" {
				t.Fatalf("%s on %s: served", tr.Tool, other)
			}
		}
	}
	// What's listed: every tool the fake lists, to any account, the unreviewed
	// ones for KIFF to ask on each call; the rows decide what's served unasked.
	var listed []mcpTool
	for _, n := range fakePaymentsTools {
		listed = append(listed, mcpTool{Name: n})
	}
	names := func(ts []mcpTool) []string {
		var out []string
		for _, t := range ts {
			out = append(out, t.Name)
		}
		return slices.Sorted(slices.Values(out))
	}
	all := names(listed)
	if got := names(s.servedFor(test, at, listed)); !slices.Equal(got, all) {
		t.Fatalf("listed to the test account: %v", got)
	}
	if got := names(s.servedFor(real, at, listed)); !slices.Equal(got, all) {
		t.Fatalf("listed to another account: %v", got)
	}
}

// livePayments is newEnv on the live floor, with the fake payments server's
// rows on the env's own fake vendor.
func livePayments(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	was := evalAppKeys
	evalAppKeys = map[string]evalApp{serverKey(e.vendor.MCPURL()): was[evalPaymentsKey]}
	t.Cleanup(func() { evalAppKeys = was })
	return e
}

// Eval C, end to end on the live floor: the test account's sign-in lists the
// four rows; a refund asked with no declared amount is refused before the
// owner sees it; asked with one, it connects, and KIFF refuses a refund over
// the Card's limit and lets one under it through.
func TestEvalCsRefundConnectsOnTheLiveFloor(t *testing.T) {
	e := livePayments(t)
	id := e.listedGrant()
	acct := "/v1/accounts/" + tenant + "/grants/" + id
	st, out := e.do("GET", acct+"/catalog", nil, nil, "k_setup")
	if st != 200 {
		t.Fatalf("catalog: %d %v", st, out)
	}
	var got []string
	for _, c := range out["tools"].([]any) {
		got = append(got, c.(map[string]any)["name"].(string))
	}
	// Every tool the fake lists: the unreviewed ones for KIFF to ask on each call.
	if slices.Sort(got); !slices.Equal(got, []string{"create_refund", "create_refund_gbp", "list_accounts", "list_charges", "payout_balance", stripeDetails, stripeRead, stripeWrite}) {
		t.Fatalf("the catalog: %v", got)
	}
	noAmount := map[string]any{"tool": "create_refund", "title": "Refund a charge", "name": "create_refund"}
	if st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{noAmount}}, nil, "k_setup"); st < 400 ||
		!strings.Contains(out["error"].(string), "no declared amount") {
		t.Fatalf("a refund with no declared amount: %d %v", st, out)
	}
	id = e.connectedRefundsOn(id)
	if d := e.refund(); d != "allowed" { // 300, under the Card's 500
		t.Fatalf("a refund under the Card's limit: %s", d)
	}
	res, err := e.kiff.Call(context.Background(), "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 600})
	if err != nil || res.Decision != "refused" {
		t.Fatalf("a refund over the Card's limit: %+v %v", res, err)
	}
}

// A grant stored listed with no catalog, before planque failed such a
// listing, answers plainly too: no "it is listed" beside "no catalog".
func TestAListedGrantWithNoCatalogAnswersPlainly(t *testing.T) {
	e := livePayments(t)
	id := e.listedGrant()
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	g.Catalog = nil
	if err := e.s.saveGrant(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id+"/catalog", nil, nil, "k_setup")
	if msg, _ := out["error"].(string); st != 409 || !strings.Contains(msg, "lists no tool planque serves on this account") || strings.Contains(msg, "it is listed") {
		t.Fatalf("the catalog: %d %v", st, out)
	}
}

// connectedRefundsOn asks the listed grant id for create_refund, its amount
// the amount argument, and approves it: connectedRefunds on a grant listed
// already.
func (e *env) connectedRefundsOn(id string) string {
	e.t.Helper()
	acct := "/v1/accounts/" + tenant + "/grants/" + id
	refund := map[string]any{"tool": "create_refund", "title": "Refund a charge", "name": "create_refund", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2}
	st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{refund}}, nil, "k_setup")
	if st != 200 {
		e.t.Fatalf("set tools: %d %v", st, out)
	}
	if st, out := e.do("POST", acct+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		e.t.Fatalf("approve: %d %v", st, out)
	}
	return id
}

// The describing read's row is judged by evalAppRow itself, not only by the
// floor beside it: served with nothing fixed, to a named test account on the
// fake payments server, and with anything fixed it has no row, so a fixed
// details read is never taken as this row's read.
func TestTheDescribingReadsRowIsUnfixedOnly(t *testing.T) {
	v := evalAppsAt(t, "https://fakevendor.example")
	s := &Server{ManagedTestTenants: map[string]bool{"ten_test": true}}
	for _, c := range []struct {
		name     string
		tenant   string
		server   string
		fixed    map[string]json.RawMessage
		reviewed bool
	}{
		{"nothing fixed", "ten_test", v.MCPURL(), nil, true},
		{"an empty fixed set", "ten_test", v.MCPURL(), map[string]json.RawMessage{}, true},
		{"fixed to an operation", "ten_test", v.MCPURL(), map[string]json.RawMessage{"stripe_api_operation_id": json.RawMessage(`"` + stripeGetCharge + `"`)}, false},
		{"any key fixed", "ten_test", v.MCPURL(), map[string]json.RawMessage{"limit": json.RawMessage(`1`)}, false},
		{"another account", "ten_other", v.MCPURL(), nil, false},
		{"another app's server", "ten_test", v.BillingURL(), nil, false},
	} {
		reviewed, money := s.evalAppRow(evalAppKeys, c.tenant, c.server, ToolRequest{Tool: stripeDetails, Fixed: c.fixed})
		if reviewed != c.reviewed || money {
			t.Fatalf("%s: reviewed %v, money %v", c.name, reviewed, money)
		}
	}
}
