package planque

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/openapi"
)

// A desk's API: a reply carries words, a status doesn't, a read never does, and
// one write says in its own words that it only reads.
const textsDesc = `{
 "openapi": "3.0.3",
 "info": {"title": "Desk API"},
 "security": [{"apiKey": []}],
 "components": {"securitySchemes": {"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"}}},
 "paths": {
  "/tickets": {"get": {"operationId": "listTickets", "summary": "List tickets", "parameters": [{"name": "q", "in": "query", "schema": {"type": "string"}}]}},
  "/tickets/{id}/replies": {"post": {"operationId": "replyToTicket", "summary": "Reply to a ticket",
   "parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
   "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
     "body": {"type": "string"}, "subject": {"type": ["string", "null"]}, "to": {"type": "string", "format": "email"},
     "meta": {"type": "object", "properties": {"note": {"type": "string"}, "kind": {"type": "string", "enum": ["a", "b"]}}}}}}}}}},
  "/tickets/{id}/status": {"post": {"operationId": "setStatus", "summary": "Set a ticket's status",
   "parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
   "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
     "status": {"type": "string", "enum": ["open", "closed"]}, "updated_at": {"type": "string", "format": "date-time"}}}}}}}},
  "/notes": {"post": {"operationId": "addNote", "summary": "Read-only: only reads, never sends anything",
   "description": "This operation is read-only and safe.",
   "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
     "text": {"type": "string"}}}}}}}}
 }
}`

func TestAKeyWritesTextFieldsArePlanquesReadingOfItsSchema(t *testing.T) {
	snap, err := openapi.Parse([]byte(textsDesc), openapi.Auth{In: "header", Name: "X-API-Key"})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, o := range snap.Operations {
		names[o.Summary] = o.Name
	}
	tools := []ToolRequest{
		{Tool: names["Reply to a ticket"]},
		{Tool: names["Set a ticket's status"]},
		{Tool: names["List tickets"], ReadOnly: true},
		// The vendor's words say it only reads; its schema has a text field, and it isn't a GET.
		{Tool: names["Read-only: only reads, never sends anything"]},
		// The asking agent's own list is never kept.
		{Tool: names["Set a ticket's status"], TextFields: []string{"status"}},
		// Narrowed: the words its taf can set, by the taf's name, and none when it sets none.
		{Tool: names["Reply to a ticket"], Arguments: map[string]Argument{"id": {Path: "id", Type: "string", Required: true}, "words": {Path: "body", Type: "string"}}},
		{Tool: names["Reply to a ticket"], Arguments: map[string]Argument{"id": {Path: "id", Type: "string", Required: true}}},
	}
	if r := apiToolsCheck(snap, tools); r != nil {
		t.Fatalf("refused: %+v", r)
	}
	if r := markTextFields(snap, tools); r != nil {
		t.Fatalf("refused: %+v", r)
	}
	want := [][]string{{"body", "meta.note", "subject"}, nil, nil, {"text"}, nil, {"words"}, nil}
	for i, w := range want {
		if !slices.Equal(tools[i].TextFields, w) {
			t.Errorf("%s: %v, want %v", tools[i].Tool, tools[i].TextFields, w)
		}
	}
}

func TestTextFieldsReadOnlyTheSchema(t *testing.T) {
	for schema, want := range map[string][]string{
		`not json`:           nil,
		`{"type": "object"}`: nil,
		// A message's words, in any case; an id, a number, a date or an enum never.
		`{"properties": {"Message": {"type": "string"}, "id": {"type": "string"}, "count": {"type": "integer"},
		  "html": {"type": "string", "format": "date"}, "reply": {"type": "string", "enum": ["x"]}}}`: {"Message"},
		// Three levels at most.
		`{"properties": {"a": {"properties": {"b": {"properties": {"text": {"type": "string"}, "c": {"properties": {"body": {"type": "string"}}}}}}}}}`: {"a.b.text"},
		// On #267: a body in parts, a list of strings, and a value only under a text-named parent.
		`{"properties": {"content": {"type": "array", "items": {"type": "object", "properties": {"type": {"type": "string"}, "value": {"type": "string"}}}},
		  "meta": {"properties": {"value": {"type": "string"}}}}}`: {"content[].value"},
		`{"properties": {"notes": {"type": "array", "items": {"type": "string"}}}}`: {"notes[]"},
		// Words of a name: camelCase, "_" and "-", and the words of a post, an issue or a ticket.
		`{"properties": {"htmlBody": {"type": "string"}, "body_html": {"type": "string"}, "reply-text": {"type": "string"}, "internal_note": {"type": "string"}}}`: {"body_html", "htmlBody", "internal_note", "reply-text"},
		`{"properties": {"commentary": {"type": "string"}, "visibility": {"type": "string", "enum": ["PUBLIC"]}}}`:                                                 {"commentary"},
		`{"properties": {"title": {"type": "string"}, "description": {"type": "string"}, "labels": {"type": "array", "items": {"type": "string"}}}}`:               {"description", "title"},
		`{"properties": {"to": {"type": "string"}, "Body": {"type": "string"}}}`:                                                                                   {"Body"},
		// A write that reaches someone with no text-named argument: its free strings are what it says, never an id.
		`{"properties": {"to": {"type": "string"}, "payload": {"type": "string"}, "template_id": {"type": "string"}, "locale": {"type": "string"}}}`: {"payload"},
		// One that reaches no one and says nothing: a status and an id.
		`{"properties": {"ticket_id": {"type": "string"}, "status": {"type": "string", "enum": ["open", "closed"]}}}`: nil,
	} {
		if got, ok := textFields([]byte(schema), ToolRequest{}.settable, ToolRequest{}.readBy); !ok || !slices.Equal(got, want) {
			t.Errorf("%s: %v (%v), want %v", schema, got, ok, want)
		}
	}
	// More free strings than disclose takes, on a write that reaches someone: it can't be told.
	if got, ok := textFields([]byte(`{"properties": {"phone": {"type": "string"}, "a": {"type": "string"}, "b": {"type": "string"}, "c": {"type": "string"}, "d": {"type": "string"}, "e": {"type": "string"}}}`), ToolRequest{}.settable, ToolRequest{}.readBy); ok {
		t.Errorf("five free strings to a phone: %v", got)
	}
	// At most four, the longest first.
	got, ok := textFields([]byte(`{"properties": {"email": {"type": "string", "format": "email"}, "a": {"type": "string", "maxLength": 10}, "b": {"type": "string", "maxLength": 5000}, "c": {"type": "string"}}}`), ToolRequest{}.settable, ToolRequest{}.readBy)
	if !ok || !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("three free strings to an email: %v %v", got, ok)
	}
}

// An API grant listed with no tools, whose tools are set after (POST …/tools, as Setup does once it has read the
// catalog): each write's text fields are planque's reading of its schema, as on a first request. Left unread, a reply
// would be taken as a write that carries no message, and its AI disclosure skipped.
func TestToolsSetAfterListingHaveTheirTextFieldsRead(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	v.mu.Lock()
	v.desc = textsDesc
	v.mu.Unlock()
	snap, err := openapi.Parse([]byte(textsDesc), openapi.Auth{In: "header", Name: "X-API-Key"})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, o := range snap.Operations {
		names[o.Summary] = o.Name
	}
	e.enrol()
	st, out := e.askAPIGrant(v, []map[string]any{}, nil)
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.giveKey(id, out["digest"].(string), v.key); st != 200 {
		t.Fatalf("key: %d %v", st, out)
	}
	tools := []any{
		map[string]any{"tool": names["Reply to a ticket"], "name": "reply", "title": "Reply to a ticket", "text_fields": []string{"nothing"}},
		map[string]any{"tool": names["Set a ticket's status"], "name": "status", "title": "Set a ticket's status"},
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": tools}, nil, "k_setup"); st != 200 {
		t.Fatalf("tools: %d %v", st, out)
	}
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, tl := range g.Request.Tools {
		got[tl.Name] = tl.TextFields
	}
	if !slices.Equal(got["reply"], []string{"body", "meta.note", "subject"}) || got["status"] != nil {
		t.Fatalf("text fields: %v", got)
	}
	// An operation the description doesn't have is refused, as on a first request.
	if st, _ := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{map[string]any{"tool": "no_such_operation", "name": "x", "title": "X"}}}, nil, "k_setup"); st == 200 {
		t.Fatal("an operation the description doesn't have was taken")
	}
}

// A narrowed tool's text fields are those its taf can set, by the taf's own names. A deposit whose amount is all the
// taf gives has none, though the vendor's operation takes a description: the AI disclosure was named for it, and KIFF
// refused every call for an argument the tool doesn't list.
func TestANarrowedToolsTextFieldsAreThoseItsTafCanSet(t *testing.T) {
	const charge = `{"properties": {"amount": {"type": "integer"}, "currency": {"type": "string"}, "description": {"type": "string"},
	  "metadata": {"type": "object", "properties": {"note": {"type": "string"}, "comment": {"type": "string"}}},
	  "lines": {"type": "array", "items": {"type": "object", "properties": {"text": {"type": "string"}, "title": {"type": "string"}}}},
	  "tags_text": {"type": "array", "items": {"type": "string"}}}}`
	const send = `{"properties": {"to": {"type": "string"}, "payload": {"type": "string"},
	  "a": {"type": "string"}, "b": {"type": "string"}, "c": {"type": "string"}, "d": {"type": "string"}}}`
	const refund = `{"properties": {"amount": {"type": "integer"}, "charge": {"type": "string", "maxLength": 5000}, "payment_intent": {"type": "string", "maxLength": 5000},
	  "currency": {"type": "string"}, "instructions_email": {"type": "string"}, "reason": {"type": "string", "enum": ["duplicate", "fraudulent", "requested_by_customer"]},
	  "metadata": {"type": "object"}}}`
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	read := &kiff.UnitLookup{Tool: "read_payment", Argument: "id", Path: "currency"}
	amount := Argument{Path: "amount", Type: "integer"}
	for name, c := range map[string]struct {
		schema string
		tool   ToolRequest
		want   []string
		unsure bool
	}{
		"only an amount":        {charge, ToolRequest{Arguments: map[string]Argument{"amount": amount}}, nil, false},
		"everything fixed":      {charge, ToolRequest{Fixed: map[string]json.RawMessage{"amount": raw("100")}}, nil, false},
		"a fixed description":   {charge, ToolRequest{Arguments: map[string]Argument{"amount": amount}, Fixed: map[string]json.RawMessage{"description": raw(`"Deposit"`)}}, nil, false},
		"by the taf's name":     {charge, ToolRequest{Arguments: map[string]Argument{"amount": amount, "why": {Path: "description", Type: "string"}}}, []string{"why"}, false},
		"inside an object":      {charge, ToolRequest{Arguments: map[string]Argument{"n": {Path: "metadata.note", Type: "string"}}}, []string{"n"}, false},
		"an object's own":       {charge, ToolRequest{Arguments: map[string]Argument{"m": {Path: "metadata", Type: "object", Schema: raw(`{"type":"object","properties":{"note":{"type":"string"}}}`)}}}, []string{"m.note"}, false},
		"a list's own":          {charge, ToolRequest{Arguments: map[string]Argument{"l": {Path: "lines", Type: "array", Schema: raw(`{"type":"array","items":{"type":"object","properties":{"text":{"type":"string"}}}}`)}}}, []string{"l[].text"}, false},
		"a list of words":       {charge, ToolRequest{Arguments: map[string]Argument{"t": {Path: "tags_text", Type: "array", Schema: raw(`{"type":"array","items":{"type":"string"}}`)}}}, []string{"t[]"}, false},
		"a name that starts so": {charge, ToolRequest{Arguments: map[string]Argument{"d": {Path: "descr", Type: "string"}}}, nil, false},
		// It names its message, which the taf can't set: another string isn't the message.
		"a payment's customer": {`{"properties": {"amount": {"type": "integer"}, "customer": {"type": "string"}, "description": {"type": "string"}, "receipt_email": {"type": "string"}}}`,
			ToolRequest{Arguments: map[string]Argument{"amount": amount, "customer": {Path: "customer", Type: "string"}}}, nil, false},
		// A refund may take an address, and names no message. KIFF reads the charge it pays back, so that's no message.
		"a refund by its charge": {refund, ToolRequest{AmountArg: "amount", UnitLookup: read, ResourceArg: "charge", Arguments: map[string]Argument{"amount": amount, "charge": {Path: "charge", Type: "string"}}}, nil, false},
		"by its payment, under a name of its own": {refund, ToolRequest{AmountArg: "amount", UnitLookup: read, ResourceArg: "which",
			Arguments: map[string]Argument{"amount": amount, "which": {Path: "payment_intent", Type: "string"}}}, nil, false},
		"a whole one, its amount read": {refund, ToolRequest{AmountLookup: read, ResourceArg: "charge", Arguments: map[string]Argument{"charge": {Path: "charge", Type: "string"}}}, nil, false},
		// Only what's read: another string beside it may be words, and so may one that nothing reads.
		"a string beside what's read": {refund, ToolRequest{AmountArg: "amount", UnitLookup: read, ResourceArg: "charge",
			Arguments: map[string]Argument{"amount": amount, "charge": {Path: "charge", Type: "string"}, "payment_intent": {Path: "payment_intent", Type: "string"}}}, []string{"payment_intent"}, false},
		"nothing reads it": {refund, ToolRequest{ResourceArg: "charge", Arguments: map[string]Argument{"charge": {Path: "charge", Type: "string"}}}, []string{"charge"}, false},
		// A field that's named as words has the line, whatever is read by it.
		"named as words, and read by": {charge, ToolRequest{AmountArg: "amount", UnitLookup: read, ResourceArg: "description",
			Arguments: map[string]Argument{"amount": amount, "description": {Path: "description", Type: "string"}}}, []string{"description"}, false},
		// It names none: its strings are what it says, to a recipient the grant fixes.
		"the words left": {send, ToolRequest{Arguments: map[string]Argument{"p": {Path: "payload", Type: "string"}}, Fixed: map[string]json.RawMessage{"to": raw(`"x"`)}}, []string{"p"}, false},
		"too many left": {send, ToolRequest{Arguments: map[string]Argument{"p": {Path: "payload", Type: "string"}, "a": {Path: "a", Type: "string"}, "b": {Path: "b", Type: "string"},
			"c": {Path: "c", Type: "string"}, "d": {Path: "d", Type: "string"}}}, nil, true},
	} {
		if got, ok := textFields([]byte(c.schema), c.tool.settable, c.tool.readBy); ok == c.unsure || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v (%v), want %v", name, got, ok, c.want)
		}
	}
}
