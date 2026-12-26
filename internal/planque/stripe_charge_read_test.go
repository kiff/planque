package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Invariant: a look at one charge answers the charge with no way in: no receipt_url, and no card's fingerprint, in its text, its
// structured content or the operation's record. Who paid, and the card's last four, stay, as in the list of charges
// Category: data out
// Attack: a refund taf's lookup, which goes ahead with no ask, hands the charge's receipt page (opens with no sign-in)
// to the model and its record
func TestAStripeChargeReadAnswersNoLink(t *testing.T) {
	for _, structured := range []bool{false, true} {
		e := newEnv(t)
		e.vendor.ChargeStructured = structured
		e.enrol()
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
			"tools": []any{chargeRead("charge_lookup")}}, nil, "k_setup")
		if st != 201 {
			t.Fatalf("request: %d %v", st, out)
		}
		if st, out := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 {
			t.Fatalf("confirm: %d %v", st, out)
		}
		// The stand-in isn't at Stripe's address: its connection is Stripe's by the reviewed entry.
		g, err := e.s.loadGrant(context.Background(), tenant, out["id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		g.Request.CatalogEntry = StripeEntry
		if err := e.s.saveGrant(context.Background(), g); err != nil {
			t.Fatal(err)
		}
		e.kiff.Cards["k_taf"] = map[string]int64{"charge_lookup": 0}
		res, err := e.kiff.Call(context.Background(), "k_taf", "charge_lookup", map[string]any{"charge": "ch_1"})
		if err != nil || res.Decision != "allowed" {
			t.Fatalf("structured %v: call: %+v %v", structured, res, err)
		}
		got := strings.ReplaceAll(string(res.Result), `\"`, `"`) // Stripe's text block holds its JSON
		for _, leak := range []string{"pay.stripe.com", "Xt5EWLLDS7FJjR1c"} {
			if strings.Contains(got, leak) {
				t.Fatalf("structured %v: the answer carries %q: %s", structured, leak, got)
			}
		}
		for _, want := range []string{`"currency":"eur"`, `"amount_captured":100000`, `"disputed":false`, `"id":"ch_1"`, `"last4":"4242"`, `"name":"ACustomer"`} {
			if !strings.Contains(strings.ReplaceAll(got, " ", ""), want) {
				t.Fatalf("structured %v: the answer lacks %s, which KIFF's refund case or the taf reads: %s", structured, want, got)
			}
		}
		// The record kept of the operation is the same cut answer.
		items, err := e.kv.Query(context.Background(), tenantPK(tenant), "")
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if strings.Contains(string(it.Doc), "pay.stripe.com") || strings.Contains(string(it.Doc), "Xt5EWLLDS7FJjR1c") {
				t.Fatalf("structured %v: a record keeps the charge's link or its card's fingerprint: %s", structured, it.SK)
			}
		}
	}
}

// Invariant: through the relay, a charge read whose grant lets the taf set expand sends nothing when it does
// Category: data out
// Attack: a Coach-drafted charge read that names expand returns the invoice whole, hosted page and all
func TestAStripeChargeReadThatExpandsSendsNothing(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	read := chargeRead("charge_lookup")
	read["arguments"].(map[string]any)["expand"] = map[string]any{"path": "parameters.expand", "type": "string"}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{read}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	if st, out := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"charge_lookup": 0}
	res, err := e.kiff.Call(context.Background(), "k_taf", "charge_lookup", map[string]any{"charge": "ch_1", "expand": "invoice"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Result), CodeArgumentsRefused) || !strings.Contains(string(res.Result), "expand") {
		t.Fatalf("an expanding charge read: %+v %s", res, res.Result)
	}
	for _, c := range e.vendor.Reads {
		if c.Tool == stripeRead {
			t.Fatalf("sent to Stripe: %v", c.Args)
		}
	}
	// Without expand, the same tool reads.
	if res, err := e.kiff.Call(context.Background(), "k_taf", "charge_lookup", map[string]any{"charge": "ch_1"}); err != nil || strings.Contains(string(res.Result), "pay.stripe.com") || !strings.Contains(string(res.Result), "amount_captured") {
		t.Fatalf("the plain read: %+v %v", res, err)
	}
}

// Invariant: one charge's receipt link is left out by whatever name the look goes: Stripe's named tool, or the operation it's
// pinned to, in any case
// Category: data out
// Attack: the look is made by another way of joining Stripe, or its operation is written "getchargescharge", and the receipt's
// page goes to the taf
func TestOneChargesReceiptIsLeftOutByAnyName(t *testing.T) {
	const charge = `{"id":"ch_1","object":"charge","amount":800,"billing_details":{"name":"Anna"},"receipt_url":"https://pay.stripe.com/receipts/payment/anna",` +
		`"payment_method_details":{"card":{"last4":"4242","fingerprint":"Xt5EWLLDS7FJjR1c"}}}`
	for _, look := range []string{"STRIPE_RETRIEVE_CHARGE", "GetChargesCharge", "getchargescharge"} {
		out, _ := withoutLinks("stripe", look, asked{look: true, args: json.RawMessage(`{"id":"ch_1"}`)}, json.RawMessage(charge))
		for _, gone := range []string{"pay.stripe.com", "Xt5EWLLDS7FJjR1c"} {
			if strings.Contains(string(out), gone) {
				t.Errorf("%s: its answer holds %s: %s", look, gone, out)
			}
		}
		for _, kept := range []string{`"amount":800`, "Anna", "4242"} {
			if !strings.Contains(string(out), kept) {
				t.Errorf("%s: its answer lost %s: %s", look, kept, out)
			}
		}
	}
}

// Invariant: the look loses the same on Stripe's own server, at its real address, whatever its path, and by its reviewed entry
// Category: data out
// Attack: the connection is made by hand to Stripe's address, or to another path of it, and its answer goes on as an unknown app's
func TestOneChargesReceiptIsLeftOutAtStripesOwnAddress(t *testing.T) {
	const charge = `{"id":"ch_1","object":"charge","amount":800,"receipt_url":"https://pay.stripe.com/receipts/payment/anna",` +
		`"payment_method_details":{"card":{"last4":"4242","fingerprint":"Xt5EWLLDS7FJjR1c"}}}`
	look := GrantedTool{ToolRequest: ToolRequest{Tool: stripeRead, ReadOnly: true}}
	for name, r := range map[string]Request{
		"its address":        {Server: stripeServer},
		"another path of it": {Server: "https://mcp.stripe.com/v2"},
		"its reviewed entry": {Server: "https://vendor.example/mcp", CatalogEntry: StripeEntry},
	} {
		for _, args := range []string{`{"stripe_api_operation_id":"GetChargesCharge"}`, `{"stripe_api_operation_id":"getchargescharge"}`} {
			o := (&Server{}).wayOutOf(&Grant{Request: r}, look, asked{look: true, args: json.RawMessage(args)})
			out, _ := json.Marshal(o.leaves(toolResult(charge, false)))
			for _, gone := range []string{"pay.stripe.com", "Xt5EWLLDS7FJjR1c"} {
				if strings.Contains(string(out), gone) {
					t.Errorf("%s, %s: its answer holds %s: %s", name, args, gone, out)
				}
			}
			if !strings.Contains(string(out), "4242") || !strings.Contains(string(out), "800") {
				t.Errorf("%s: its answer lost what a taf reads: %s", name, out)
			}
		}
	}
}
