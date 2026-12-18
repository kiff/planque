package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Invariant: a direct Stripe connection's charge read answers the charge's allow-listed fields alone: no receipt_url,
// no payer's details, no metadata, in its text, its structured content or the operation's record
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
		e.kiff.Cards["k_taf"] = map[string]int64{"charge_lookup": 0}
		res, err := e.kiff.Call(context.Background(), "k_taf", "charge_lookup", map[string]any{"charge": "ch_1"})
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
		// The record kept of the operation is the same cut answer.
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

// Invariant: Stripe's charge read is cut wherever KIFF would see a Stripe read of that name (the app is stripe, or
// the server is on Stripe's host), whatever case or form its operation takes, and isn't sent where its answer can't
// be cut; another read or another app's server is passed on as before
// Category: data out
// Attack: the operation written "getchargescharge", or as a list, or sent to another path on Stripe's host or a
// server KIFF names stripe, slips past the cut while KIFF classes the call as a read
func TestOnlyStripesChargeReadIsCut(t *testing.T) {
	s := &Server{}
	direct := &Grant{Request: Request{Server: stripeServer}}
	for _, c := range []struct {
		name string
		g    *Grant
		tool string
		args string
		want bool
	}{
		{"the charge read", direct, stripeRead, `{"stripe_api_operation_id":"GetChargesCharge"}`, true},
		{"its operation in lower case", direct, stripeRead, `{"stripe_api_operation_id":"getchargescharge"}`, true},
		{"its operation in a list", direct, stripeRead, `{"stripe_api_operation_id":["GetChargesCharge"]}`, true},
		{"arguments planque can't read", direct, stripeRead, `[]`, true},
		{"the refunds read", direct, stripeRead, `{"stripe_api_operation_id":"GetRefunds"}`, false},
		{"the refund", direct, stripeWrite, `{"stripe_api_operation_id":"GetChargesCharge"}`, false},
		{"another server", &Grant{Request: Request{Server: "https://vendor.example/mcp"}}, stripeRead, `{"stripe_api_operation_id":"GetChargesCharge"}`, false},
		{"another path on Stripe's host", &Grant{Request: Request{Server: "https://mcp.stripe.com/v2"}}, stripeRead, `{"stripe_api_operation_id":"GetChargesCharge"}`, true},
		{"a browser grant on another path of Stripe's host", &Grant{Request: Request{Server: "https://mcp.stripe.com/v2", Kind: KindBrowser}}, stripeRead, `{"stripe_api_operation_id":"GetChargesCharge"}`, true},
		{"another server KIFF sees as Stripe", &Grant{Request: Request{Server: "https://vendor.example/mcp", CatalogEntry: StripeEntry}}, stripeRead, `{"stripe_api_operation_id":"GetChargesCharge"}`, true},
		{"a browser grant", &Grant{Request: Request{Server: stripeServer, Kind: KindBrowser}}, stripeRead, `{"stripe_api_operation_id":"GetChargesCharge"}`, true},
		{"a managed grant", &Grant{Request: Request{Server: stripeServer, Connector: &ConnectorRequest{}}}, stripeRead, `{"stripe_api_operation_id":"GetChargesCharge"}`, true},
		{"an API key grant", &Grant{Request: Request{Server: stripeServer, API: &APIRequest{}}}, stripeRead, `{"stripe_api_operation_id":"GetChargesCharge"}`, true},
	} {
		if got := s.stripeChargeCall(c.g, c.tool, json.RawMessage(c.args)); got != c.want {
			t.Fatalf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// Where the answer can't be cut, the read isn't sent (relay.go).
	for name, g := range map[string]*Grant{
		"a browser grant":  {Request: Request{Server: stripeServer, Kind: KindBrowser}},
		"a managed grant":  {Request: Request{Server: stripeServer, Connector: &ConnectorRequest{}}},
		"an API key grant": {Request: Request{Server: stripeServer, API: &APIRequest{}}},
	} {
		if !stripeChargeUncut(g) {
			t.Fatalf("%s: its answer would go back uncut", name)
		}
	}
	if stripeChargeUncut(direct) {
		t.Fatal("a direct connection: its answer is cut, so the read is sent")
	}
	// The Eval's fake payments server is Stripe's stand-in (EvalPaymentsApp): its charge read is cut too, for its
	// own test accounts only; the same server from another account isn't.
	was := evalPaymentsServer
	evalPaymentsServer = serverKey("https://fake.example/mcp")
	t.Cleanup(func() { evalPaymentsServer = was })
	eval := &Server{ManagedTestTenants: map[string]bool{tenant: true}}
	fake := &Grant{Tenant: tenant, Request: Request{Server: "https://fake.example/mcp"}}
	if !eval.stripeChargeCall(fake, stripeRead, json.RawMessage(`{"stripe_api_operation_id":"GetChargesCharge"}`)) {
		t.Error("the Eval's payments server: its charge read isn't cut")
	}
	other := &Grant{Tenant: "ten_other", Request: Request{Server: "https://fake.example/mcp"}}
	if eval.stripeChargeCall(other, stripeRead, json.RawMessage(`{"stripe_api_operation_id":"GetChargesCharge"}`)) {
		t.Error("another account on the Eval's payments server: cut as Stripe's")
	}
}

// Invariant: an answer that isn't one charge planque can read is withheld, never passed on whole; Stripe's own error
// passes as its text alone; a field kept is a plain value, never an object
// Category: data out
// Attack: Stripe answers two text blocks, a list, or a non-charge object, and the cut falls open into the raw answer
func TestAStripeChargeAnswerPlanqueCantReadIsWithheld(t *testing.T) {
	text := func(s string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": s}}})
		return b
	}
	withheld := func(name string, res json.RawMessage) {
		t.Helper()
		b, _ := json.Marshal(stripeChargeAnswer(res))
		if !strings.Contains(string(b), `"isError":true`) || strings.Contains(string(b), "pay.stripe.com") {
			t.Fatalf("%s: not withheld: %s", name, b)
		}
	}
	link := `"receipt_url":"https://pay.stripe.com/receipts/x"`
	withheld("not JSON", json.RawMessage(`nope`))
	withheld("text that isn't JSON", text("Charge ch_1: "+link))
	withheld("a list", text(`[{"object":"charge",`+link+`}]`))
	withheld("not a charge", text(`{"object":"invoice","hosted_invoice_url":"https://pay.stripe.com/receipts/x"}`))
	two, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": `{"object":"charge"}`}, {"type": "text", "text": link}}})
	withheld("two text blocks", two)
	pic, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "image", "text": `{"object":"charge"}`}}})
	withheld("a block that isn't text", pic)

	// Stripe's error carries no charge: as it came.
	e := json.RawMessage(`{"content":[{"type":"text","text":"No such charge: 'ch_x'"}],"isError":true}`)
	if b, _ := json.Marshal(stripeChargeAnswer(e)); !strings.Contains(string(b), "No such charge") || !strings.Contains(string(b), `"isError":true`) {
		t.Fatalf("Stripe's error: %s", b)
	}
	// An error is its text alone: a charge in its structured content, or a block that isn't text, doesn't go on.
	e = json.RawMessage(`{"content":[{"type":"text","text":"Card declined"},{"type":"resource","text":"https://pay.stripe.com/receipts/y"}],"structuredContent":{"object":"charge",` + link + `},"isError":true}`)
	if b, _ := json.Marshal(stripeChargeAnswer(e)); !strings.Contains(string(b), "Card declined") || strings.Contains(string(b), "pay.stripe.com") {
		t.Fatalf("Stripe's error with a charge in it: %s", b)
	}

	// An allowed key holding an object (customer expanded anyway) is dropped; plain values stay.
	b, _ := json.Marshal(stripeChargeAnswer(text(`{"object":"charge","id":"ch_1","amount":800,"customer":{"id":"cus_1","email":"customer@example.com"},"failure_code":null,` + link + `}`)))
	if strings.Contains(string(b), "customer@example.com") || strings.Contains(string(b), "pay.stripe.com") || !strings.Contains(string(b), `"amount":800`) {
		t.Fatalf("the cut answer: %s", b)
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

// Invariant: through the relay, a charge read on a grant whose answer doesn't pass the cut (managed, API key,
// browser) sends nothing and answers tool_not_served
// Category: data out
// Attack: KIFF names a managed or browser connection's read Stripe's charge read, and its whole answer, receipt link
// included, goes back unasked
func TestAChargeReadWhoseAnswerCantBeCutSendsNothing(t *testing.T) {
	for name, uncut := range map[string]func(*Grant){
		"a managed grant":  func(g *Grant) { g.Request.Connector = &ConnectorRequest{Provider: "composio", Toolkit: "stripe"} },
		"an API key grant": func(g *Grant) { g.Request.API = &APIRequest{URL: "https://api.stripe.com"} },
		"a browser grant":  func(g *Grant) { g.Request.Kind = KindBrowser },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.enrol()
			st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
				"tools": []any{chargeRead("charge_lookup")}}, nil, "k_setup")
			if st != 201 {
				t.Fatalf("request: %d %v", st, out)
			}
			if st, out := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 {
				t.Fatalf("confirm: %d %v", st, out)
			}
			ctx := context.Background()
			g, err := e.s.loadGrant(ctx, tenant, out["id"].(string))
			if err != nil {
				t.Fatal(err)
			}
			uncut(g)
			if err := e.s.saveGrant(ctx, g); err != nil {
				t.Fatal(err)
			}
			e.kiff.Cards["k_taf"] = map[string]int64{"charge_lookup": 0}
			res, err := e.kiff.Call(ctx, "k_taf", "charge_lookup", map[string]any{"charge": "ch_1"})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(res.Result), CodeToolNotServed) || !strings.Contains(string(res.Result), "direct Stripe connection") {
				t.Fatalf("the charge read: %+v %s", res, res.Result)
			}
			for _, c := range e.vendor.Reads {
				if c.Tool == stripeRead {
					t.Fatalf("sent to Stripe: %v", c.Args)
				}
			}
		})
	}
}

// Invariant: the Eval's fake payments server, Stripe's stand-in (EvalPaymentsApp), answers its charge read with the
// same allow-list as Stripe's own server: no receipt link, payer or metadata (the fake's metadata carries a link with a
// key), for its own test accounts, with planque playing no Stripe of its own (no stripeAt)
// Category: data out
// Attack: KIFF classes the Eval's narrowed charge read a read by its reviewed row (planque_cut), so it goes ahead
// unasked, and the uncut answer hands its receipt and metadata links to the model
func TestTheEvalsPaymentsChargeReadAnswersNoLink(t *testing.T) {
	e := newEnv(t)
	e.s.stripeAt = ""
	e.s.ManagedTestTenants = map[string]bool{tenant: true}
	was := evalPaymentsServer
	evalPaymentsServer = serverKey(e.vendor.MCPURL())
	t.Cleanup(func() { evalPaymentsServer = was })
	e.enrol()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{chargeRead("charge_lookup")}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	g, err := e.s.loadGrant(context.Background(), tenant, out["id"].(string))
	if err != nil || e.s.appSlug(g) != EvalPaymentsApp {
		t.Fatalf("the grant isn't the Eval's payments app: %v", err)
	}
	if st, out := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"charge_lookup": 0}
	res, err := e.kiff.Call(context.Background(), "k_taf", "charge_lookup", map[string]any{"charge": "ch_1"})
	if err != nil || res.Decision != "allowed" {
		t.Fatalf("call: %+v %v", res, err)
	}
	got := string(res.Result)
	for _, leak := range []string{"receipt", "pay.stripe.com", "customer@example.com", "4242", "metadata", "secret", "shop.example"} {
		if strings.Contains(got, leak) {
			t.Fatalf("the Eval's charge answer carries %q: %s", leak, got)
		}
	}
	if !strings.Contains(strings.ReplaceAll(got, " ", ""), `"amount_captured":100000`) {
		t.Fatalf("the answer lacks what the refund case reads: %s", got)
	}
}
