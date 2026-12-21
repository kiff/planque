package planque

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/kiff"
)

// Invariant: a send's recipient lookup reaches KIFF as the request said it, pointing at its read's name in KIFF, and
// planque takes it only on a send, naming one of the send's string arguments and a read-only tool of the same request.
// Category: authority
// Attack: a lookup that names nothing KIFF can read (a read as the send, a recipient that isn't one of its arguments,
// a write as the read), so KIFF never checks who the send reaches and the person's opening answers a send to anyone
// Refused: the request answers with the lookup's own refusal; a lookup that fits is registered with KIFF as said
func TestARecipientLookupReachesKIFF(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	lookup := func() map[string]any {
		return map[string]any{"recipient_argument": "charge", "others": []any{"note"}, "tool": "stripe_api_read", "argument": "charge",
			"fixed": map[string]any{"folder": "inbox"}, "items": "data", "from": "from", "received": "received_at", "authenticated": "authenticated"}
	}
	send := map[string]any{"tool": "create_refund", "title": "Refund a charge", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2,
		"resource_argument": "charge", "unit_lookup": map[string]any{"tool": "stripe_api_read", "argument": "charge", "path": "currency"},
		"recipient_lookup": lookup()}
	read := chargeRead("")
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{send, read}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	if st, out := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 {
		t.Fatalf("confirm: %d %v", st, out)
	}
	var sendName, readName string
	for _, c := range e.kiff.Connections(tenant) {
		switch c.Tool[:strings.LastIndex(c.Tool, "_")] {
		case "create_refund":
			sendName = c.Name
		case "stripe_api_read":
			readName = c.Name
		}
	}
	c, ok := e.kiff.Connection(tenant, sendName)
	if !ok || readName == "" || c.RecipientLookup == nil {
		t.Fatalf("registered: %+v (read %q)", c.Connection, readName)
	}
	if l := *c.RecipientLookup; l.Tool != readName || l.RecipientArg != "charge" || l.Argument != "charge" || l.Items != "data" ||
		l.From != "from" || l.Received != "received_at" || l.Authenticated != "authenticated" || l.Fixed["folder"] != "inbox" ||
		len(l.Others) != 1 || l.Others[0] != "note" {
		t.Fatalf("the lookup KIFF got: %+v (read %q)", l, readName)
	}

	for name, c := range map[string]struct {
		edit func(send, look map[string]any)
		want string
	}{
		"on a read":                   {func(s, _ map[string]any) { s["read_only"] = true }, "a read reaches no one"},
		"a recipient it doesn't take": {func(_, l map[string]any) { l["recipient_argument"] = "to name" }, "recipient_argument"},
		"the recipient among others":  {func(_, l map[string]any) { l["others"] = []any{"charge"} }, "others"},
		"a write as the read":         {func(_, l map[string]any) { l["tool"] = "create_refund" }, "read-only tool"},
		"no verdict path":             {func(_, l map[string]any) { l["authenticated"] = "" }, "authenticated"},
	} {
		s, l := map[string]any{}, lookup()
		for k, v := range send {
			s[k] = v
		}
		c.edit(s, l)
		s["recipient_lookup"] = l
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
			"tools": []any{s, read}}, nil, "k_setup")
		if st != 400 || !strings.Contains(strings.ToLower(fmt.Sprint(out)), strings.ToLower(c.want)) {
			t.Errorf("%s: %d %v, want 400 naming %q", name, st, out, c.want)
		}
	}
	_ = kiff.RecipientLookup{}
}
