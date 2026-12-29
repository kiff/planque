package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// readyOn is KIFF's question asked with a browse_act call on read: the answer, as the relay gives it.
func readyOn(e *browserEnv, g *Grant, read any, steps ...map[string]any) map[string]any {
	e.t.Helper()
	params, _ := json.Marshal(map[string]any{"name": browseAct, "arguments": map[string]any{"url": fakes.ShopCheckoutFR, "read": read, "steps": steps}})
	return e.s.readyAnswer(context.Background(), g, params)
}

// controlOn is what the read of a page says of one of its controls.
func controlOn(sc map[string]any, ref string) map[string]any {
	for _, c := range sc["page"].(map[string]any)["controls"].([]any) {
		if c := c.(map[string]any); c["ref"] == ref {
			return c
		}
	}
	return nil
}

// Invariant: what the page's read already knows a press needs is said before anybody is asked about the call, every step at once, and never of a call said as the read shows it
//
// Category: authority
// Attack: a person says yes to a call whose press may place an order, and the call is then refused for not saying so, its yes lost
// Refused: KIFF's question before the yes is answered not ready, naming every step whose press the read marks and that doesn't say it as shown, and nothing reaches the browser
func TestAPressThatMayOrderIsSaidBeforeAnybodyIsAsked(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopCheckoutFR})
	read, cmd := sc["read"], controlOn(sc, "cmd")
	if cmd["may_place_an_order"] == nil {
		t.Fatalf("the read doesn't say what the press may do: %v", cmd)
	}
	sent := e.b.Sent()

	// Two presses, neither said: one refusal names both.
	out := readyOn(e, g, read, map[string]any{"press": "email", "key": "Enter"}, map[string]any{"click": "cmd", "label": "Commander", "submits": true})
	words, _ := out["words"].(string)
	if out["ready"] != false || out["call"] != true || out["code"] != browser.CodeMayOrder || !strings.Contains(words, "step 1 (email)") || !strings.Contains(words, "step 2 (cmd)") {
		t.Fatalf("two presses unsaid: %v", out)
	}

	// The total said otherwise than the read gives it.
	if out := readyOn(e, g, read, map[string]any{"click": "cmd", "may_place_an_order": "0.01 EUR"}); out["code"] != browser.CodeMayOrder {
		t.Fatalf("another total: %v", out)
	}

	// Said as the read shows it: ready, as today, and the person is asked.
	said := map[string]any{"fill": "email", "value": "x"}
	press := map[string]any{"click": "cmd", "label": "Commander", "submits": true, "may_place_an_order": cmd["may_place_an_order"]}
	if cmd["saved_way_to_pay"] != nil {
		press["saved_way_to_pay"] = cmd["saved_way_to_pay"]
	}
	if out := readyOn(e, g, read, said, press); out["ready"] != true || len(out) != 1 {
		t.Fatalf("said as the read shows it: %v", out)
	}

	// A fill that presses nothing needs nothing said; one that says it is named.
	if out := readyOn(e, g, read, map[string]any{"fill": "email", "value": "x"}); out["ready"] != true {
		t.Fatalf("a fill alone: %v", out)
	}
	if out := readyOn(e, g, read, map[string]any{"fill": "email", "value": "x", "may_place_an_order": cmd["may_place_an_order"]}); out["code"] != browser.CodeMayOrder || !strings.Contains(out["words"].(string), "may place no order") {
		t.Fatalf("a fill that says it may order: %v", out)
	}
	if e.b.Sent() != sent {
		t.Fatalf("asking reached the browser: %d steps", e.b.Sent()-sent)
	}
}

// Invariant: where the question carries no call, another tool, a read planque didn't keep, a page with no press that may order, or the owner's Chrome or a browser that doesn't tell the taf, the answer is today's
func TestTheQuestionAnswersAsTodayWhereTheReadSaysNothingOfOrders(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopCheckoutFR})
	unsaid := map[string]any{"click": "cmd"}
	ready := func(name string, out map[string]any) {
		t.Helper()
		if out["ready"] != true || len(out) != 1 {
			t.Errorf("%s: %v", name, out)
		}
	}
	ready("no call", e.s.readyAnswer(context.Background(), g, nil))
	ready("a call with no name", e.s.readyAnswer(context.Background(), g, json.RawMessage(`{"arguments":{}}`)))
	other, _ := json.Marshal(map[string]any{"name": browseOpen, "arguments": map[string]any{"url": fakes.ShopCheckoutFR, "read": sc["read"], "steps": []any{unsaid}}})
	ready("another tool", e.s.readyAnswer(context.Background(), g, other))
	ready("a read nobody kept", readyOn(e, g, "0123456789abcdef.0123456789ab", unsaid))
	ready("no read", readyOn(e, g, "", unsaid))

	_, plain := e.call(g, browseOpen, map[string]any{"url": fakes.ShopLogin})
	ready("a page with no press that may order", readyOn(e, g, plain["read"], map[string]any{"click": "signin", "may_place_an_order": "1.00 EUR"}))

	older := newBrowserEnv(t)
	og := older.connect()
	older.b.Contract = browser.OrderFactsContract - 1
	_, osc := older.call(og, browseOpen, map[string]any{"url": fakes.ShopCheckoutFR})
	ready("a browser that doesn't tell the taf", readyOn(older, og, osc["read"], unsaid))
}
