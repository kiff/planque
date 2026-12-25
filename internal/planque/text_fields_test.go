package planque

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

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
  "/refunds": {"post": {"operationId": "refund", "summary": "Refund a charge",
   "requestBody": {"required": true, "content": {"application/json": {"schema": {"type": "object", "properties": {
     "charge": {"type": "string"}, "amount": {"type": "integer"}, "instructions_email": {"type": "string"}}}}}}}},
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
		// The charge a refund pays back is no message, though the operation may take an address.
		{Tool: names["Refund a charge"], AmountArg: "amount"},
	}
	if r := apiToolsCheck(snap, tools); r != nil {
		t.Fatalf("refused: %+v", r)
	}
	markTextFields(snap, tools)
	want := [][]string{{"body", "meta.note", "subject"}, nil, nil, {"text"}, nil, {"words"}, nil, nil}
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
		// A write that may reach somebody and names no message: its other strings say which record it is about.
		`{"properties": {"email": {"type": "string"}, "avatar": {"type": "string"}, "name": {"type": "string"}, "role": {"type": "string"}}}`: nil,
		// One that reaches no one and says nothing: a status and an id.
		`{"properties": {"ticket_id": {"type": "string"}, "status": {"type": "string", "enum": ["open", "closed"]}}}`: nil,
	} {
		if got := textFields([]byte(schema), ToolRequest{}.settable); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", schema, got, want)
		}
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
	const refund = `{"properties": {"amount": {"type": "integer"}, "charge": {"type": "string", "maxLength": 5000}, "payment_intent": {"type": "string", "maxLength": 5000},
	  "currency": {"type": "string"}, "instructions_email": {"type": "string"}, "reason": {"type": "string", "enum": ["duplicate", "fraudulent", "requested_by_customer"]},
	  "metadata": {"type": "object"}}}`
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	amount := Argument{Path: "amount", Type: "integer"}
	for name, c := range map[string]struct {
		schema string
		tool   ToolRequest
		want   []string
	}{
		"only an amount":        {charge, ToolRequest{Arguments: map[string]Argument{"amount": amount}}, nil},
		"everything fixed":      {charge, ToolRequest{Fixed: map[string]json.RawMessage{"amount": raw("100")}}, nil},
		"a fixed description":   {charge, ToolRequest{Arguments: map[string]Argument{"amount": amount}, Fixed: map[string]json.RawMessage{"description": raw(`"Deposit"`)}}, nil},
		"by the taf's name":     {charge, ToolRequest{Arguments: map[string]Argument{"amount": amount, "why": {Path: "description", Type: "string"}}}, []string{"why"}},
		"inside an object":      {charge, ToolRequest{Arguments: map[string]Argument{"n": {Path: "metadata.note", Type: "string"}}}, []string{"n"}},
		"an object's own":       {charge, ToolRequest{Arguments: map[string]Argument{"m": {Path: "metadata", Type: "object", Schema: raw(`{"type":"object","properties":{"note":{"type":"string"}}}`)}}}, []string{"m.note"}},
		"a list's own":          {charge, ToolRequest{Arguments: map[string]Argument{"l": {Path: "lines", Type: "array", Schema: raw(`{"type":"array","items":{"type":"object","properties":{"text":{"type":"string"}}}}`)}}}, []string{"l[].text"}},
		"a list of words":       {charge, ToolRequest{Arguments: map[string]Argument{"t": {Path: "tags_text", Type: "array", Schema: raw(`{"type":"array","items":{"type":"string"}}`)}}}, []string{"t[]"}},
		"a name that starts so": {charge, ToolRequest{Arguments: map[string]Argument{"d": {Path: "descr", Type: "string"}}}, nil},
		// It names its message, which the taf can't set: another string isn't the message.
		"a payment's customer": {`{"properties": {"amount": {"type": "integer"}, "customer": {"type": "string"}, "description": {"type": "string"}, "receipt_email": {"type": "string"}}}`,
			ToolRequest{Arguments: map[string]Argument{"amount": amount, "customer": {Path: "customer", Type: "string"}}}, nil},
		// A refund may take an address and names no message: the charge it pays back isn't one.
		"a refund by its charge":  {refund, ToolRequest{AmountArg: "amount", Arguments: map[string]Argument{"amount": amount, "charge": {Path: "charge", Type: "string"}}}, nil},
		"a refund by its payment": {refund, ToolRequest{Arguments: map[string]Argument{"payment_intent": {Path: "payment_intent", Type: "string"}}}, nil},
		// Money goes, and it names its message: the line has its place.
		"a payment that says what for": {charge, ToolRequest{AmountArg: "amount", Arguments: map[string]Argument{"amount": amount, "description": {Path: "description", Type: "string"}}}, []string{"description"}},
	} {
		if got := textFields([]byte(c.schema), c.tool.settable); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
