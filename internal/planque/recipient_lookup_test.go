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
	// A mail send and a read of the mailbox by sender, as a mail app's own tools are: what a send's recipient lookup is
	// declared over (the send's one recipient, read from the messages they wrote in).
	e.vendor.ChangeTools = func(tools []map[string]any) []map[string]any {
		return append(tools,
			map[string]any{"name": "send_email", "title": "Send an email", "description": "Send an email from the mailbox.", "inputSchema": map[string]any{"type": "object",
				"properties": map[string]any{"to": map[string]any{"type": "string", "format": "email"}, "cc": map[string]any{"type": "string", "format": "email"},
					"subject": map[string]any{"type": "string"}, "body": map[string]any{"type": "string"}},
				"required": []string{"to", "subject", "body"}}},
			map[string]any{"name": "list_messages", "description": "List the mailbox's messages from one address.", "inputSchema": map[string]any{"type": "object",
				"properties": map[string]any{"from": map[string]any{"type": "string"}, "folder": map[string]any{"type": "string", "enum": []string{"inbox", "sent"}}},
				"required":   []string{"from"}}, "annotations": map[string]any{"readOnlyHint": true}})
	}
	e.enrol()
	lookup := func() map[string]any {
		return map[string]any{"recipient_argument": "to", "others": []any{"cc"}, "tool": "list_messages", "argument": "from",
			"fixed": map[string]any{"folder": "inbox"}, "items": "data", "from": "from", "received": "received_at", "authenticated": "authenticated"}
	}
	// A real send: a mail send with one recipient (to) and one other who reads it (cc), over a read of the mailbox.
	send := map[string]any{"tool": "send_email", "title": "Send an email", "recipient_lookup": lookup()}
	read := map[string]any{"tool": "list_messages", "title": "Read who wrote in", "read_only": true}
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
		case "send_email":
			sendName = c.Name
		case "list_messages":
			readName = c.Name
		}
	}
	c, ok := e.kiff.Connection(tenant, sendName)
	if !ok || readName == "" || c.RecipientLookup == nil {
		t.Fatalf("registered: %+v (read %q)", c.Connection, readName)
	}
	if l := *c.RecipientLookup; l.Tool != readName || l.RecipientArg != "to" || l.Argument != "from" || l.Items != "data" ||
		l.From != "from" || l.Received != "received_at" || l.Authenticated != "authenticated" || l.Fixed["folder"] != "inbox" ||
		len(l.Others) != 1 || l.Others[0] != "cc" {
		t.Fatalf("the lookup KIFF got: %+v (read %q)", l, readName)
	}

	for name, c := range map[string]struct {
		edit func(send, look map[string]any)
		want string
	}{
		"on a read":                   {func(s, _ map[string]any) { s["read_only"] = true }, "a read reaches no one"},
		"a recipient it doesn't take": {func(_, l map[string]any) { l["recipient_argument"] = "to name" }, "recipient_argument"},
		"the recipient among others":  {func(_, l map[string]any) { l["others"] = []any{"to"} }, "others"},
		"a write as the read":         {func(_, l map[string]any) { l["tool"] = "send_email" }, "read-only tool"},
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
