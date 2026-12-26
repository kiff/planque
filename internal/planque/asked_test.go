package planque

import (
	"fmt"
	"strings"
	"testing"
)

// saidOnce fails for a fault of an answer that isn't said, or is said twice, by its words, and gives the whole answer.
func saidOnce(t *testing.T, st int, out map[string]any, words ...string) {
	t.Helper()
	said := fmt.Sprint(out["error"])
	if st != 400 {
		t.Fatalf("%d %v", st, out)
	}
	for _, w := range words {
		if n := strings.Count(said, w); n != 1 {
			t.Errorf("%q is said %d times: %s", w, n, said)
		}
	}
	if also, _ := out["also"].([]any); len(also) != len(words)-1 {
		t.Errorf("%d faults for %d: %s", len(also)+1, len(words), said)
	}
}

// wrongRefund is a refund as an agent asked for one in seven requests, each refused for another thing: a field the operation
// doesn't take on the look, another on the refund, no title, no amount declared, and another account named.
func wrongRefund() []any {
	tools := aRefund("payment")
	look, refund := tools[0].(map[string]any), tools[1].(map[string]any)
	look["arguments"] = map[string]any{"id": map[string]any{"path": "parameters.charge_id", "type": "string"}}
	delete(refund, "title")
	for _, k := range []string{"amount_argument", "amount_unit", "amount_scale", "unit_lookup"} {
		delete(refund, k)
	}
	other := map[string]any{"tool": "stripe_api_read", "name": "read_other", "title": "Look somewhere else", "read_only": true,
		"fixed_arguments": map[string]any{"stripe_api_operation_id": "GetChargesCharge", "stripe_context": "acct_other"},
		"arguments":       map[string]any{"id": map[string]any{"path": "parameters.id", "type": "string"}}}
	return []any{look, refund, other, map[string]any{"tool": "stripe_api_execute", "name": "run_it", "title": "Run it"}}
}

// Coach asked for one refund seven times in twenty seconds, and each request was refused for another fault. Through a sign-in
// that's there, everything wrong is in the first answer, each fault once, and what's put right by it is taken at the second.
func TestARequestOnASignInIsRefusedOnceForAllOfIt(t *testing.T) {
	faults := []string{"GetChargesCharge takes no field charge_id", "PostRefunds takes no field payment", "each tool needs a title", "names another account than this connection's",
		"has no tool named stripe_api_execute"}
	for name, ask := range map[string]func(e *env, id string, tools []any) (int, map[string]any){
		"used again": func(e *env, id string, tools []any) (int, map[string]any) {
			return e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_refunds", "agent_name": "Refunds", "tools": tools}, nil, "k_setup")
		},
		"its tools set": func(e *env, id string, tools []any) (int, map[string]any) {
			return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": tools}, nil, "k_setup")
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			id := e.detailsGrant()
			before := len(mustQuery(t, e))
			st, out := ask(e, id, wrongRefund())
			saidOnce(t, st, out, faults...)
			if n := len(mustQuery(t, e)); n != before {
				t.Errorf("a refused request left %d records", n-before)
			}
			if st, out := ask(e, id, aRefund("charge")); st != 200 && st != 201 {
				t.Fatalf("put right: %d %v", st, out)
			}
		})
	}
}

// On a key it's the same: what the API's description says, what the money rule asks for and what has no room for the line that
// says an AI wrote it, in one answer, whether the key is new, used again, or was just asked for tools.
func TestARequestOnAKeyIsRefusedOnceForAllOfIt(t *testing.T) {
	wrong := func() []map[string]any {
		return append(deposit(func(m map[string]any) {
			delete(m, "amount_argument")
			delete(m, "amount_unit")
			delete(m, "amount_scale")
			delete(m, "title")
		}),
			map[string]any{"tool": "PostNothing", "name": "nothing", "title": "Do nothing"},
			map[string]any{"tool": "PostPaymentLinks", "name": "make_link", "title": "Make a link", "fixed_arguments": map[string]any{"colour": "red"}},
			map[string]any{"tool": "PostProxy", "name": "send_on", "title": "Send a request"})
	}
	words := []string{"takes a payment, so it's served narrowed", "leave out request.httpMethod", "each tool needs a title", "no operation named PostNothing", "fixed argument colour isn't one of"}
	e, v, id := onAKey(t)
	before := len(mustQuery(t, e))
	st, out := e.again(id, wrong())
	saidOnce(t, st, out, words...)
	st, out = e.askAPIGrant(v, wrong(), nil)
	saidOnce(t, st, out, words...)
	if n := len(mustQuery(t, e)); n != before {
		t.Errorf("two refused requests left %d records", n-before)
	}
	if st, out := e.again(id, refundsOnAKey()); st != 201 {
		t.Fatalf("put right: %d %v", st, out)
	}
}

// A profile that doesn't fit is one fault among the others: a request with it was refused for it alone, then for its tools.
func TestAProfileThatDoesntFitIsSaidWithTheRest(t *testing.T) {
	e := newEnv(t)
	id := e.detailsGrant()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": id, "agent": "agt_refunds", "agent_name": "Refunds", "tools": aRefund("payment"),
		"profile": map[string]any{"version": "not one"}}, nil, "k_setup")
	if st != 400 || !strings.Contains(fmt.Sprint(out["error"]), "PostRefunds takes no field payment") || !strings.Contains(fmt.Sprint(out["error"]), "profile") {
		t.Fatalf("%d %v", st, out)
	}
}

// noDetails is the vendor's describing tool refusing every read.
func noDetails(tool string) (any, string) {
	if tool == "stripe_api_details" {
		return nil, "try again later"
	}
	return nil, ""
}

// The look at an operation's fields fails: a write that rests on it is refused, on a sign-in used again as where its tools are
// set, and what's wrong beside it is said all the same. Nothing is bound by guess, and nobody is asked.
func TestAWriteWhoseFieldsCantBeReadIsRefused(t *testing.T) {
	e := newEnv(t)
	id := e.listedGrant()
	e.vendor.Answers = noDetails
	tools := aRefund("charge")
	delete(tools[0].(map[string]any), "title")
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": tools}, nil, "k_setup")
	saidOnce(t, st, out, "each tool needs a title", "refund_payment narrows stripe_api_write to PostRefunds, but its fields couldn't be read", "read_charge narrows stripe_api_read to GetChargesCharge, but its fields couldn't be read")
	if g, err := e.s.loadGrant(t.Context(), tenant, id); err != nil || g.Status != StatusListed || len(g.Request.Tools) != 0 {
		t.Fatalf("the grant after it: %+v %v", g, err)
	}

	e = newEnv(t)
	from := e.connect().ID
	e.vendor.Answers = noDetails
	st, out = e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"reuse": from, "agent": "agt_refunds", "agent_name": "Refunds", "tools": aRefund("charge")}, nil, "k_setup")
	saidOnce(t, st, out, "refund_payment narrows stripe_api_write to PostRefunds, but its fields couldn't be read", "read_charge narrows stripe_api_read to GetChargesCharge, but its fields couldn't be read")
}

// One thing is said of a tool where the rest rests on it: a write asked read-only is said once, by the app's own description
// and not again by what its list calls a read; and one whose arguments the app refuses isn't also told that its message can't
// be found among them, while another tool's is.
func TestAFaultThatRestsOnAnotherIsntSaid(t *testing.T) {
	e, v := stripeShop(t)
	unclear := func(op string) string {
		return `"/` + op + `": {"post": {"operationId": "` + op + `", "summary": "Send it", "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
			"phone": {"type": "string"}, "a": {"type": "string"}, "b": {"type": "string"}, "c": {"type": "string"}, "d": {"type": "string"}, "e": {"type": "string"}}}}}}}},`
	}
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+unclear("PostSend")+unclear("PostTell"), 1)
	st, out := e.askAPIGrant(v, []map[string]any{}, nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.giveKey(id, out["digest"].(string), v.key); st != 200 {
		t.Fatalf("key: %d %v", st, out)
	}
	st, out = e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{
		map[string]any{"tool": "PostPaymentLinks", "name": "make_link", "title": "Make a link", "read_only": true},
		map[string]any{"tool": "PostSend", "name": "send_it", "title": "Send it", "fixed_arguments": map[string]any{"colour": "red"}},
		map[string]any{"tool": "PostTell", "name": "tell_it", "title": "Tell it"}}}, nil, "k_setup")
	said := fmt.Sprint(out)
	if st != 400 || strings.Count(said, "field:read_only") != 1 || !strings.Contains(said, "fixed argument colour isn't one of") ||
		strings.Contains(said, "PostSend reaches someone") || !strings.Contains(said, "PostTell reaches someone, but planque can't tell which of its fields carries the message") {
		t.Fatalf("%d %v", st, out)
	}
}

// An operation a big API lacks is one fault among the others too: its description is read by the operations asked for, and one
// it hasn't kept what the others lack from being said.
func TestABigAPIsMissingOperationIsSaidWithTheRest(t *testing.T) {
	e, v := stripeShop(t)
	var more strings.Builder
	for i := range 510 {
		fmt.Fprintf(&more, `"/things/%d": {"get": {"operationId": "getThing%d", "summary": "Read thing %d"}},`, i, i, i)
	}
	v.desc = strings.Replace(shopDesc, `"paths": {`, `"paths": {`+refundDesc+more.String(), 1)
	st, out := e.askAPIGrant(v, []map[string]any{{"tool": "PostNothing", "name": "nothing", "title": "Do nothing"},
		{"tool": "PostPaymentLinks", "name": "make_link", "title": "Make a link", "fixed_arguments": map[string]any{"colour": "red"}},
		{"tool": "PostProxy", "name": "send_on", "title": "Send a request"}}, nil)
	saidOnce(t, st, out, "no operation named PostNothing", "fixed argument colour isn't one of", "leave out request.httpMethod")
}
