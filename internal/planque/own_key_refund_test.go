package planque

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/planque/deploy/guides"
	"github.com/kiff/planque/internal/words"
)

// refundDesc adds to the stand-in Stripe the two calls a refund takes: the refund, and the read of the charge it's for.
const refundDesc = `"/refunds": {"post": {"operationId": "PostRefunds", "summary": "Create a refund", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
   "charge": {"type": "string", "description": "The id of the charge to refund"}, "amount": {"type": "integer"}, "reason": {"type": "string"}}}}}}}},
  "/charges/{charge}": {"get": {"operationId": "GetChargesCharge", "summary": "Read a charge", "parameters": [{"name": "charge", "in": "path", "required": true, "schema": {"type": "string"}}],
   "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "object", "properties": {"id": {"type": "string"}, "amount": {"type": "integer"}, "currency": {"type": "string"}}}}}}}}},
  `

// refundsOnAKey is a refund as Stripe's guide has it asked for on a key: the read of the charge, and the refund.
func refundsOnAKey() []map[string]any {
	charge := map[string]any{"path": "charge", "type": "string", "required": true}
	return []map[string]any{
		{"tool": "GetChargesCharge", "name": "read_charge", "title": "Read a payment", "read_only": true, "fixed_arguments": map[string]any{}, "arguments": map[string]any{"charge": charge}},
		{"tool": "PostRefunds", "name": "refund_payment", "title": "Refund a payment",
			"amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2, "resource_argument": "charge",
			"unit_lookup": map[string]any{"tool": "read_charge", "argument": "charge", "path": "currency"},
			"arguments":   map[string]any{"charge": charge, "amount": map[string]any{"path": "amount", "type": "integer", "required": true}}},
	}
}

// Somebody whose Stripe is connected by their own key has refunds done on that key, asked for as Stripe's guide says it. Coach
// had asked them to sign in at Stripe a second time.
func TestARefundGoesOnThePersonsOwnKey(t *testing.T) {
	e, v := stripeShop(t)
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+refundDesc, 1)
	guide, _, _ := guides.Adapted("stripe")
	for _, says := range []string{"**The Stripe the account already has comes first,** and a job there is on its\n  money", "**`PostRefunds`:**", "**On a sign-in,** the same three", "for the taf to set. It finds the\n  payment and refunds it by that id", "it asks which, never for\n  an id", "Say so\n  before you ask for a key", "`GetChargesCharge`", "`unit_lookup`",
		"never set up the saved card in its place", "planque pins\n  the mode and the account: leave both out", "Before a card that moves money, say\n  which it is"} {
		if !strings.Contains(guide, says) {
			t.Errorf("the guide doesn't say %q", says)
		}
	}
	// Which money a connection moves is said once, with how it connects: lines about it in three places read as a choice, and
	// somebody whose sign-in is in test mode was asked "Test first" or "Real refunds", which it can't do.
	if _, after, _ := strings.Cut(guide, "\n## Tools a job usually needs"); strings.Contains(after, "eal money") || strings.Contains(after, "ask which") {
		t.Error("the guide speaks of real money again after it said how Stripe connects")
	}
	st, out := e.askAPIGrant(v, refundsOnAKey(), nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	if st, out := e.giveKey(out["id"].(string), out["digest"].(string), v.key); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("key: %d %v", st, out)
	}
	for _, name := range []string{"read_charge", "refund_payment"} {
		if _, ok := e.kiff.Connection(tenant, name); !ok {
			t.Errorf("%s isn't in KIFF", name)
		}
	}
}

// A refund with no amount isn't sent, also where whoever asked for the tool left its amount optional: to Stripe it's the whole
// charge, and the Card counts what's given. Any tool whose amount is counted is held to it.
func TestARefundWithNoAmountIsNotSent(t *testing.T) {
	refund := ToolRequest{Tool: "PostRefunds", Name: "refund_payment", AmountArg: "amount", Arguments: map[string]Argument{
		"charge": {Path: "charge", Type: "string", Required: true}, "amount": {Path: "amount", Type: "integer"}, "reason": {Path: "reason", Type: "string"}}}
	if raw, err := refund.vendorArgs(map[string]any{"charge": "ch_1"}); err == nil || !strings.Contains(err.Error(), "amount is required") {
		t.Fatalf("no amount: %s %v", raw, err)
	}
	if raw, err := refund.vendorArgs(map[string]any{"charge": "ch_1", "amount": json.Number("500")}); err != nil || string(raw) != `{"amount":500,"charge":"ch_1"}` {
		t.Fatalf("with one, and no reason: %s %v", raw, err)
	}
}

// A refund's request reads its charge's currency. The operation asks for that, by its address, before anybody gives a key.
func TestARefundsCurrencyIsReadWhateverIsNamed(t *testing.T) {
	e, v := stripeShop(t)
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+refundDesc, 1)
	charge := map[string]any{"path": "charge", "type": "string", "required": true}
	for name, change := range map[string]func(m map[string]any){
		"named":     func(m map[string]any) { m["resource_argument"] = "charge" },
		"not named": func(map[string]any) {},
		"under another name": func(m map[string]any) {
			m["arguments"] = map[string]any{"which": charge, "amount": map[string]any{"path": "amount", "type": "integer", "required": true}}
		},
		"with no argument for it": func(m map[string]any) {
			m["fixed_arguments"] = map[string]any{"charge": "ch_1"}
			m["arguments"] = map[string]any{"amount": map[string]any{"path": "amount", "type": "integer", "required": true}}
		},
	} {
		m := map[string]any{"tool": "PostRefunds", "name": "refund_payment", "title": "Refund a payment", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2,
			"arguments": map[string]any{"charge": charge, "amount": map[string]any{"path": "amount", "type": "integer", "required": true}}}
		change(m)
		if st, out := e.askAPIGrant(v, []map[string]any{m}, nil); st != 400 || !strings.Contains(mustJSONString(out), "names no unit_lookup") {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
}

// A big API's connection keeps what its first taf's job took. A plumber's deposits go by his key, and his next taf refunds on
// it: he gives no key again, and one yes is all. planque had answered that Stripe has no such operation, and Coach asked for
// a second key.
func TestTheNextJobOnAKeyTakesOtherOperations(t *testing.T) {
	e, v := stripeShop(t)
	var more strings.Builder
	for i := range 510 {
		fmt.Fprintf(&more, `"/things/%d": {"get": {"operationId": "getThing%d", "summary": "Read thing %d"}},`, i, i, i)
	}
	big := strings.Replace(shopDesc, `"paths": {`, `"paths": {`+refundDesc+more.String(), 1)
	v.desc = big
	st, out := e.askAPIGrant(v, deposit(nil), map[string]any{"agent_name": "Deposits"})
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.giveKey(id, out["digest"].(string), v.key); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("key: %d %v", st, out)
	}
	next := func(tools []map[string]any) (int, map[string]any) {
		t.Helper()
		return e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_refunds", "agent_name": "Refunds", "person": "owner", "tools": tools,
			// Whoever asks can't say where it's read, nor where the key goes.
			"api": map[string]any{"url": v.elsewhere.URL + "/openapi.json", "base": v.elsewhere.URL + "/v1", "auth": map[string]any{"in": "query", "name": "k"}}}, nil, "k_setup")
	}
	waiting := len(listed(t, e, ""))
	// Held to the description as a new key's tools are: an operation it hasn't, and money with no amount to count.
	for why, tools := range map[string][]map[string]any{
		"PostNothing": {{"tool": "PostNothing", "title": "Do nothing"}},
		"unit_lookup": func() []map[string]any {
			tools := refundsOnAKey()
			delete(tools[1], "unit_lookup")
			return tools
		}(),
		"total": {{"tool": "PostRefunds", "name": "refund_payment", "title": "Refund a payment", "amount_argument": "total", "amount_unit": "EUR", "amount_scale": 2}},
	} {
		if st, out := next(tools); st != 400 || !strings.Contains(mustJSONString(out), why) {
			t.Errorf("%s: %d %v", why, st, out)
		}
	}
	// One that can't be read now says so, and not that the app has no such operation.
	v.mu.Lock()
	v.desc = "gone"
	v.mu.Unlock()
	if st, out := next(refundsOnAKey()); st != 400 || strings.Contains(out["error"].(string), "no operation") {
		t.Errorf("not read: %d %v", st, out)
	}
	v.mu.Lock()
	v.desc = big
	v.mu.Unlock()
	if now := len(listed(t, e, "")); now != waiting {
		t.Errorf("a refusal left a request: %d, were %d", now, waiting)
	}
	st, out = next(refundsOnAKey())
	if st != 201 || out["status"] != StatusPending {
		t.Fatalf("on the key that's there: %d %v", st, out)
	}
	if text := out["text"].(string); !strings.Contains(text, "no second key") || !strings.Contains(text, "Refund a payment") {
		t.Errorf("the card: %q", text)
	}
	second := out["id"].(string)
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+second+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("one yes: %d %v", st, out)
	}
	was, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	now, err := e.s.loadGrant(t.Context(), tenant, second)
	if err != nil {
		t.Fatal(err)
	}
	// Its key goes where it went: the same server, in the same place.
	if a, b := was.Request.API, now.Request.API; now.TokenOf != id || a.Base != b.Base || a.URL != b.URL || a.Auth.Name != b.Auth.Name || a.Auth.In != b.Auth.In {
		t.Errorf("on %q's key: %+v, was %+v", now.TokenOf, b, a)
	}
	// The first has what it had, and the next has its own job's operations alone.
	for grant, want := range map[string]string{id: "PostPaymentIntents", second: "GetChargesCharge PostRefunds"} {
		snap, err := e.s.loadSnapshot(t.Context(), tenant, grant)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, o := range snap.Operations {
			names = append(names, o.Name)
		}
		if got := strings.Join(names, " "); got != want {
			t.Errorf("%s keeps %q, want %q", grant, got, want)
		}
	}
	for _, name := range []string{"read_charge", "refund_payment", "take_deposit"} {
		if _, ok := e.kiff.Connection(tenant, name); !ok {
			t.Errorf("%s isn't in KIFF", name)
		}
	}
}

// A connection cut to operations its person signed by name stays cut: another job's operation isn't read in beside them.
func TestASignedSelectionIsNoWiderForTheNextJob(t *testing.T) {
	e, v := stripeShop(t)
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+refundDesc, 1)
	st, out := e.askAPIGrant(v, deposit(nil), map[string]any{"api": map[string]any{"url": v.URL + "/openapi.json", "base": v.URL + "/v1",
		"auth": map[string]any{"in": "header", "name": "X-API-Key"}, "operations": []string{"PostPaymentIntents"}}})
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.giveKey(id, out["digest"].(string), v.key); st != 200 {
		t.Fatalf("key: %d %v", st, out)
	}
	st, out = e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_refunds", "tools": refundsOnAKey()}, nil, "k_setup")
	if st != 400 || !strings.Contains(out["error"].(string), "no operation named PostRefunds") {
		t.Errorf("another job's operation: %d %v", st, out)
	}
}

// A key given for looking is asked to pay money back: where they sign, its person reads that it only looked until now, and
// whose money it is. Once one taf may, the next has no such line, also after that one has ended; and one that only looks never.
func TestAKeyThatOnlyLookedSaysSoWhereMoreIsSigned(t *testing.T) {
	e, v := stripeShop(t)
	keysSayTheirMode(t, v)
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+refundDesc, 1)
	look := func(name string) []map[string]any {
		m := refundsOnAKey()[0]
		m["name"] = name
		return []map[string]any{m}
	}
	st, out := e.askAPIGrant(v, look("look"), nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.giveKey(id, out["digest"].(string), v.key); st != 200 {
		t.Fatalf("key: %d %v", st, out)
	}
	tafs := 0
	next := func(says bool, what string, tools []map[string]any) map[string]any {
		t.Helper()
		tafs++
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": fmt.Sprintf("agt_next_%d", tafs), "tools": tools}, nil, "k_setup")
		if st != 201 {
			t.Fatalf("%s: %d %v", what, st, out)
		}
		if text := out["text"].(string); strings.Contains(text, words.FirstChangeIn("en")) != says {
			t.Errorf("%s: %q", what, text)
		}
		return out
	}
	named := func(n string) []map[string]any {
		tools := refundsOnAKey()
		tools[0]["name"], tools[1]["name"] = "read_"+n, "refund_"+n
		tools[1]["unit_lookup"].(map[string]any)["tool"] = "read_" + n
		return tools
	}
	next(false, "another look", look("look_2"))
	next(true, "one nobody answers", named("a"))
	first := next(true, "the first to refund", named("b"))
	if text := first["text"].(string); !strings.HasSuffix(text, words.FirstChangeIn("en")+"\n"+words.MoneyModeIn("en").Test) {
		t.Errorf("where they sign: %q", text)
	}
	grant := "/v1/accounts/" + tenant + "/grants/" + first["id"].(string)
	if st, out := e.do("POST", grant+"/approve", map[string]string{"digest": first["digest"].(string)}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("yes: %d %v", st, out)
	}
	// What the app describes after that yes adds nothing to it.
	v.mu.Lock()
	v.desc = strings.ReplaceAll(v.desc, "/refunds", "/other_refunds")
	v.mu.Unlock()
	snap, err := e.s.loadSnapshot(t.Context(), tenant, first["id"].(string))
	if err != nil || len(snap.Operations) == 0 || strings.Contains(mustJSONString(snap), "other_refunds") {
		t.Errorf("what was signed: %v %s", err, mustJSONString(snap))
	}
	next(false, "the next to refund", named("c"))
	if st, _ := e.do("DELETE", grant, nil, e.phone, ""); st != 200 {
		t.Fatalf("end it: %d", st)
	}
	next(false, "after the first has ended", named("d"))
}
