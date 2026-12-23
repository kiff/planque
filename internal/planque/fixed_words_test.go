package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/openapi"
)

// A message whose every word the request fixes has no field for the line that says an AI agent wrote it: refused when
// it reaches somebody, whoever set the recipient. Words the taf writes, a call that reaches nobody, and one that
// carries no words aren't.
func TestAMessageFixedWholeIsRefusedWhenItReachesSomebody(t *testing.T) {
	const mail = `{"properties": {"to": {"type": "string", "format": "email"}, "subject": {"type": "string"}, "body": {"type": "string"}, "template_id": {"type": "string"}}}`
	const pay = `{"properties": {"amount": {"type": "integer"}, "currency": {"type": "string"}, "description": {"type": "string"}, "receipt_email": {"type": "string"}}}`
	const event = `{"properties": {"summary": {"type": "string"}, "start": {"type": "string"}, "attendees": {"type": "array", "items": {"type": "object", "properties": {"email": {"type": "string"}}}}}}`
	const chat = `{"properties": {"channel": {"type": "string"}, "text": {"type": "string"}}}`
	const reply = `{"properties": {"id": {"type": "string"}, "body": {"type": "string"}}}`
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	str := func(path string) Argument { return Argument{Path: path, Type: "string"} }
	type fixed = map[string]json.RawMessage
	type args = map[string]Argument
	for name, c := range map[string]struct {
		schema  string
		tool    ToolRequest
		refused bool
	}{
		"words fixed, the taf says to whom": {mail, ToolRequest{Tool: "send", Arguments: args{"to": str("to")}, Fixed: fixed{"body": raw(`"Thank you."`)}}, true},
		"words and recipient fixed":         {mail, ToolRequest{Tool: "send", Fixed: fixed{"to": raw(`"x"`), "body": raw(`"Thank you."`)}}, true},
		"the taf writes the subject":        {mail, ToolRequest{Tool: "send", Arguments: args{"about": str("subject")}, Fixed: fixed{"to": raw(`"x"`), "body": raw(`"Thank you."`)}}, false},
		"the taf writes it all":             {mail, ToolRequest{Tool: "send"}, false},
		"a recipient and no words":          {mail, ToolRequest{Tool: "add_contact", Arguments: args{"to": str("to")}, Fixed: fixed{"template_id": raw(`"t1"`)}}, false},
		"a channel's post, fixed":           {chat, ToolRequest{Tool: "post", Fixed: fixed{"channel": raw(`"c1"`), "text": raw(`"Done."`)}}, true},
		"a reply to a record, fixed":        {reply, ToolRequest{Tool: "replyToTicket", Arguments: args{"id": str("id")}, Fixed: fixed{"body": raw(`"Thank you."`)}}, true},
		"a deposit":                         {pay, ToolRequest{Tool: "charge", Arguments: args{"amount": {Path: "amount", Type: "integer"}}, Fixed: fixed{"currency": raw(`"eur"`)}}, false},
		"a deposit with a fixed note":       {pay, ToolRequest{Tool: "charge", Arguments: args{"amount": {Path: "amount", Type: "integer"}}, Fixed: fixed{"description": raw(`"Deposit"`)}}, false},
		"a deposit whose receipt is mailed": {pay, ToolRequest{Tool: "charge", Arguments: args{"amount": {Path: "amount", Type: "integer"}, "mail": str("receipt_email")}, Fixed: fixed{"description": raw(`"Deposit"`)}}, true},
		"an event with nobody invited":      {event, ToolRequest{Tool: "add", Arguments: args{"start": str("start")}, Fixed: fixed{"summary": raw(`"Delivery"`)}}, false},
		"an event with fixed guests":        {event, ToolRequest{Tool: "add", Arguments: args{"start": str("start")}, Fixed: fixed{"summary": raw(`"Delivery"`), "attendees": raw(`[{"email":"x"}]`)}}, true},
		"a read":                            {mail, ToolRequest{Tool: "find", ReadOnly: true, Fixed: fixed{"to": raw(`"x"`), "body": raw(`"Thank you."`)}}, false},
		"no schema":                         {``, ToolRequest{Tool: "send", Fixed: fixed{"body": raw(`"Thank you."`)}}, false},
	} {
		r := fixedWordsRefusal(c.tool, raw(c.schema))
		if (r != nil) != c.refused || r != nil && (r.Code != refWordsFixed || !strings.Contains(r.Msg, "leave the message's text open")) {
			t.Errorf("%s: %+v, want refused %v", name, r, c.refused)
		}
		if listed := fixedWordsListed([]ToolRequest{c.tool}, []CatalogTool{{Name: c.tool.Tool, InputSchema: raw(c.schema)}}); (listed != nil) != c.refused {
			t.Errorf("%s, as listed: %+v, want refused %v", name, listed, c.refused)
		}
	}
}

// Through planque's own routes: a reply fixed whole is refused when it's asked for, with the way on; and on a
// connection approved before that, its call is refused and nothing reaches the vendor.
func TestAReplyFixedWholeIsRefusedAtSetupAndAtTheCall(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	v.mu.Lock()
	v.desc = textsDesc
	v.mu.Unlock()
	snap, err := openapi.Parse([]byte(textsDesc), openapi.Auth{In: "header", Name: "X-API-Key"})
	if err != nil {
		t.Fatal(err)
	}
	reply := ""
	for _, o := range snap.Operations {
		if o.Summary == "Reply to a ticket" {
			reply = o.Name
		}
	}
	id := map[string]any{"path": "id", "type": "string", "required": true}
	e.enrol()
	st, out := e.askAPIGrant(v, []map[string]any{{"tool": reply, "name": "say_thanks", "title": "Say thank you",
		"fixed_arguments": map[string]any{"body": "Thank you."}, "arguments": map[string]any{"id": id}}}, nil)
	if st != 400 || out["code"] != refWordsFixed || !strings.Contains(out["error"].(string), "leave the message's text open") {
		t.Fatalf("a reply fixed whole: %d %v", st, out)
	}
	// The same when the tools are set once the app is listed.
	_, out = e.askAPIGrant(v, []map[string]any{}, nil)
	later := out["id"].(string)
	if st, out := e.giveKey(later, out["digest"].(string), v.key); st != 200 {
		t.Fatalf("key: %d %v", st, out)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+later+"/tools", map[string]any{"tools": []any{map[string]any{"tool": reply, "name": "say_thanks", "title": "Say thank you",
		"fixed_arguments": map[string]any{"body": "Thank you."}, "arguments": map[string]any{"id": id}}}}, nil, "k_setup"); st != 400 || out["code"] != refWordsFixed {
		t.Fatalf("a reply fixed whole, set later: %d %v", st, out)
	}
	st, out = e.askAPIGrant(v, []map[string]any{{"tool": reply, "name": "say_thanks", "title": "Say thank you",
		"arguments": map[string]any{"id": id, "words": map[string]any{"path": "body", "type": "string"}}}}, nil)
	if st != 201 {
		t.Fatalf("a reply the taf writes: %d %v", st, out)
	}
	grant := out["id"].(string)
	if st, out := e.giveKey(grant, out["digest"].(string), v.key); st != 200 {
		t.Fatalf("key: %d %v", st, out)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"say_thanks": 0}
	sent := func() (n int) {
		for _, c := range v.seen() {
			if c.Method == "POST" && strings.HasSuffix(c.Path, "/replies") {
				n++
			}
		}
		return n
	}
	ctx := context.Background()
	call := func(args map[string]any) (string, bool) {
		t.Helper()
		res, err := e.kiff.Call(ctx, "k_taf", "say_thanks", args)
		if err != nil {
			t.Fatal(err)
		}
		return resultText(t, res.Result)
	}
	if text, isErr := call(map[string]any{"id": "t1", "words": "Thanks!"}); isErr || sent() != 1 {
		t.Fatalf("the taf's own words: %s (%d sent)", text, sent())
	}
	// As a connection approved before setup refused it: the words are the grant's.
	g, err := e.s.loadGrant(ctx, tenant, grant)
	if err != nil {
		t.Fatal(err)
	}
	delete(g.Tools[0].Arguments, "words")
	g.Tools[0].Fixed = map[string]json.RawMessage{"body": json.RawMessage(`"Thank you."`)}
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	if text, isErr := call(map[string]any{"id": "t1"}); !isErr || !strings.Contains(text, "leave the message's text open") || !strings.Contains(text, "Nothing was sent") || sent() != 1 {
		t.Fatalf("fixed whole, approved before: %s (%d sent)", text, sent())
	}
}

// The same on an app signed in to, whose schema is the one its server listed.
func TestAMessageFixedWholeIsRefusedAtTheCallOfASignedInApp(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	const mail = `{"type":"object","properties":{"to":{"type":"string"},"body":{"type":"string"},"n":{"type":"integer"}}}`
	for i := range g.Tools {
		if g.Tools[i].Name != "create_refund" {
			continue
		}
		g.Tools[i].Fixed = map[string]json.RawMessage{"to": json.RawMessage(`"x"`), "body": json.RawMessage(`"Thank you."`)}
		g.Tools[i].VendorInputSchema = json.RawMessage(mail)
		for j := range g.Catalog {
			if g.Catalog[j].Name == g.Tools[i].Tool {
				g.Catalog[j].InputSchema = json.RawMessage(mail)
			}
		}
	}
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	res, err := e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 100})
	if err != nil {
		t.Fatal(err)
	}
	if text, isErr := resultText(t, res.Result); !isErr || !strings.Contains(text, "leave the message's text open") {
		t.Fatalf("fixed whole on a signed-in app: %s", text)
	}
}
