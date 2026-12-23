package planque

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

// inForms is shopDesc with its bodies as forms, as Stripe takes them, and a payment's nested fields; encoding is what
// the description says of how they're written.
func inForms(t *testing.T, encoding string) string {
	t.Helper()
	d := strings.ReplaceAll(shopDesc, `"application/json": {"schema"`, `"application/x-www-form-urlencoded": {`+encoding+`"schema"`)
	d = strings.Replace(d, `"amount": {"type": "integer"},`, `"amount": {"type": "integer"}, "metadata": {"type": "object"}, "automatic_payment_methods": {"type": "object", "properties": {"enabled": {"type": "boolean"}, "allow_redirects": {"type": "string"}}},`, 1)
	if !strings.Contains(d, "x-www-form") || !strings.Contains(d, "automatic_payment_methods") {
		t.Fatal("setup: the description isn't in forms")
	}
	return d
}

const stripesWay = `"encoding": {"automatic_payment_methods": {"explode": true, "style": "deepObject"}, "metadata": {"explode": true, "style": "deepObject"}}, `

// aDepositByCard is the plumber's payment as Coach asks for it: no page to go to after, which only a nested field says.
func aDepositByCard(m map[string]any) {
	fixed := m["fixed_arguments"].(map[string]any)
	fixed["automatic_payment_methods.enabled"], fixed["automatic_payment_methods.allow_redirects"] = true, "never"
	m["arguments"].(map[string]any)["job"] = map[string]any{"path": "metadata.job", "type": "string"}
}

// "Take a €120 deposit." It was refused by planque's own form, at any amount, after the person had approved it. The
// payment leaves, written as Stripe's description says.
func TestADepositWithNestedFixedValuesReachesTheApp(t *testing.T) {
	e, v := stripeShop(t)
	v.desc = inForms(t, stripesWay)
	e.kiff.Cards["k_taf"]["take_deposit"] = 500
	st, out := e.askAPIGrant(v, deposit(aDepositByCard), nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	if st, out := e.giveKey(out["id"].(string), out["digest"].(string), v.key); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("key: %d %v", st, out)
	}
	res, err := e.kiff.Call(context.Background(), "k_taf", "take_deposit", map[string]any{"amount": 120, "payment_method": "pm_1", "job": "boiler"})
	if err != nil || res.Decision != "allowed" {
		t.Fatalf("%+v %v", res, err)
	}
	calls := v.seen()
	if len(calls) != 1 {
		text, _ := resultText(t, res.Result)
		t.Fatalf("%d calls: %s", len(calls), text)
	}
	if sent, _ := url.QueryUnescape(calls[0].Sent); sent != "amount=120&automatic_payment_methods[allow_redirects]=never&automatic_payment_methods[enabled]=true&currency=eur&metadata[job]=boiler&payment_method=pm_1" {
		t.Fatalf("sent %s", sent)
	}
}

// What a description doesn't say how to write is refused when the connection is asked for, to Coach, who can change it:
// never at the payment, to a person who has approved it.
func TestWhatCantBeWrittenIsRefusedWhenAskedFor(t *testing.T) {
	for name, c := range map[string]struct {
		change func(map[string]any)
		field  string
	}{
		"fixed": {aDepositByCard, "automatic_payment_methods"},
		"left to the taf": {func(m map[string]any) {
			m["arguments"].(map[string]any)["job"] = map[string]any{"path": "metadata.job", "type": "string"}
		}, "metadata"},
		"an object of the taf's": {func(m map[string]any) {
			m["arguments"].(map[string]any)["about"] = map[string]any{"path": "metadata", "type": "object", "schema": map[string]any{"type": "object", "properties": map[string]any{"job": map[string]any{"type": "string"}}}}
		}, "metadata"},
		"nothing nested": {nil, ""},
	} {
		e, v := stripeShop(t)
		v.desc = inForms(t, "")
		st, out := e.askAPIGrant(v, deposit(c.change), nil)
		if c.field == "" {
			if st != 201 {
				t.Errorf("%s: %d %v", name, st, out)
			}
			continue
		}
		if st != 400 || out["code"] != refUnwritable || out["field"] != c.field || !strings.Contains(out["error"].(string), "doesn't say how its nested fields are written") {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
}
