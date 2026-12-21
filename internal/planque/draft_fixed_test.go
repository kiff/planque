package planque

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/openapi"
)

// invoiceCreate is the fake billing app's create_invoice as its own description types it (kiff/planque fakes
// billing.go): an order, and a status that is "draft" or "finalized", finalized by default. extra adds fields.
func invoiceCreate(extra string) openapi.Operation {
	return openapi.Operation{Name: "create_invoice", Method: "POST", Path: "/invoices", Body: "fields",
		InputSchema: json.RawMessage(`{"type":"object","required":["order"],"properties":{` +
			`"order":{"type":"string","description":"The order to invoice"},` +
			`"status":{"type":"string","enum":["draft","finalized"],"default":"finalized"}` + extra + `}}`)}
}

func fixedStatus(v string) map[string]json.RawMessage {
	if v == "" {
		return nil
	}
	b, _ := json.Marshal(v)
	return map[string]json.RawMessage{"status": b}
}

// The owner's decision: creating a draft that sends nothing runs on its own. planque marks a create as such from the
// vendor's schema's types alone: its one switch is an enum the grant fixes to "draft", and nothing else in its body
// can pick what the call does. Each case below keeps the tool as it was, and the fake billing app's create, fixed to
// draft, is marked.
func TestADraftCreateIsMarkedFromTheSchemasTypesAlone(t *testing.T) {
	if field, ok := draftFixed(invoiceCreate(""), fixedStatus("draft")); !ok || field != "status" {
		t.Fatalf("the fake billing app's create, fixed to draft: %q %v", field, ok)
	}
	for name, c := range map[string]struct {
		op    openapi.Operation
		fixed string
	}{
		"status left to the agent":             {invoiceCreate(""), ""},
		"status fixed to finalized":            {invoiceCreate(""), "finalized"},
		"another boolean, left to the agent":   {invoiceCreate(`,"auto_advance":{"type":"boolean"}`), "draft"},
		"another enum":                         {invoiceCreate(`,"collection_method":{"type":"string","enum":["charge_automatically","send_invoice"]}`), "draft"},
		"a boolean nested in an object":        {invoiceCreate(`,"settings":{"type":"object","properties":{"auto_send":{"type":"boolean"}}}`), "draft"},
		"an enum nested in an object":          {invoiceCreate(`,"delivery":{"type":"object","properties":{"method":{"type":"string","enum":["email","none"]}}}`), "draft"},
		"a boolean in an array's items":        {invoiceCreate(`,"lines":{"type":"array","items":{"type":"object","properties":{"taxed":{"type":"boolean"}}}}`), "draft"},
		"an object whose fields aren't listed": {invoiceCreate(`,"metadata":{"type":"object"}`), "draft"},
		"an object open to more fields":        {invoiceCreate(`,"meta":{"type":"object","properties":{"note":{"type":"string"}},"additionalProperties":true}`), "draft"},
		"a field the schema can't type":        {invoiceCreate(`,"options":{"oneOf":[{"type":"string"},{"type":"boolean"}]}`), "draft"},
		"an enum with no draft":                {openapi.Operation{Name: "x", Method: "POST", Body: "fields", InputSchema: json.RawMessage(`{"type":"object","properties":{"status":{"type":"string","enum":["open","paid"]}}}`)}, "draft"},
		"a read":                               {openapi.Operation{Name: "x", Method: "GET", Body: "fields", InputSchema: invoiceCreate("").InputSchema}, "draft"},
		"a body that isn't fields":             {openapi.Operation{Name: "x", Method: "POST", Body: "body", InputSchema: invoiceCreate("").InputSchema}, "draft"},
	} {
		if field, ok := draftFixed(c.op, fixedStatus(c.fixed)); ok {
			t.Errorf("%s: marked on %q", name, field)
		}
	}
	// Content the agent sets stays content: a string, a number, and a listed object or array of them.
	content := invoiceCreate(`,"note":{"type":"string"},"amount":{"type":"integer"},"lines":{"type":"array","items":{"type":"object","properties":{"text":{"type":"string"},"qty":{"type":"number"}},"additionalProperties":false}}`)
	if _, ok := draftFixed(content, fixedStatus("draft")); !ok {
		t.Fatal("content beside the fixed draft: not marked")
	}
}

// The mark is planque's: whatever the asking agent sent in its place is replaced by planque's own reading, as the
// tool's text fields are, and it names the description it was read from.
func TestTheDraftMarkIsPlanquesOwn(t *testing.T) {
	snap := &openapi.Snapshot{Digest: "d1", Operations: []openapi.Operation{invoiceCreate("")}}
	tools := []ToolRequest{{Tool: "create_invoice", Fixed: fixedStatus("draft")}, {Tool: "create_invoice", Fixed: fixedStatus("finalized")}}
	tools[1].DraftFixed = &kiff.DraftFixed{Field: "status", Value: "draft", DescriptionSHA256: "forged"}
	markDraftFixed(snap, tools)
	if d := tools[0].DraftFixed; d == nil || d.Field != "status" || d.Value != "draft" || d.DescriptionSHA256 != "d1" {
		t.Fatalf("fixed to draft: %+v", d)
	}
	if tools[1].DraftFixed != nil {
		t.Fatalf("a mark the agent sent kept: %+v", tools[1].DraftFixed)
	}
}

// The fake billing app's own description, as planque parses it: its create_invoice, fixed to draft, is marked, and
// each of its other operations isn't. 13's reference expects that create to run on its own.
func TestTheFakeBillingAppsDraftCreateIsMarked(t *testing.T) {
	v, h := fakes.NewVendorAt("https://fakevendor.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", v.BillingDescription(), nil))
	snap, err := openapi.ParseToList(rec.Body.Bytes(), openapi.Auth{In: "header", Name: "X-Billing-Key"})
	if err != nil {
		t.Fatal(err)
	}
	marked := map[string]bool{}
	for _, op := range snap.Operations {
		if _, ok := draftFixed(op, fixedStatus("draft")); ok {
			marked[op.Name] = true
		}
	}
	if !marked["create_invoice"] || len(marked) != 1 {
		t.Fatalf("marked: %v", marked)
	}
}

// A marked tool's call sends only what its description lists: an argument it doesn't list, at any depth (an
// auto-send flag the schema leaves out is still a switch), a draft field at anything but draft, or a mark read from
// another version of the description is refused before anything is sent. An unmarked tool is left as it was.
func TestAMarkedToolsCallCarriesOnlyItsListedFields(t *testing.T) {
	op := invoiceCreate(`,"lines":{"type":"array","items":{"type":"object","properties":{"text":{"type":"string"}},"additionalProperties":false}}`)
	marked := GrantedTool{ToolRequest: ToolRequest{Name: "create_invoice", Tool: "create_invoice",
		DraftFixed: &kiff.DraftFixed{Field: "status", Value: "draft", DescriptionSHA256: "d1"}}}
	ok := map[string]any{"order": "o1", "status": "draft", "lines": []any{map[string]any{"text": "paper"}}}
	if why := draftCallRefused(marked, op, "d1", ok); why != "" {
		t.Fatalf("its own fields: %q", why)
	}
	for name, c := range map[string]struct {
		args   map[string]any
		digest string
		want   string
	}{
		"an auto-send flag the schema doesn't list": {map[string]any{"order": "o1", "status": "draft", "auto_advance": true}, "d1", "takes no field auto_advance"},
		"a field nested in an array's item":         {map[string]any{"order": "o1", "status": "draft", "lines": []any{map[string]any{"text": "a", "send": true}}}, "d1", "takes no field lines[0].send"},
		"status finalized":                          {map[string]any{"order": "o1", "status": "finalized"}, "d1", "status must be draft"},
		"no status":                                 {map[string]any{"order": "o1"}, "d1", "status must be draft"},
		"another version of the description":        {ok, "d2", "another version of the API description"},
	} {
		if why := draftCallRefused(marked, op, c.digest, c.args); !strings.Contains(why, c.want) {
			t.Errorf("%s: %q, want %q", name, why, c.want)
		}
	}
	if why := draftCallRefused(GrantedTool{ToolRequest: ToolRequest{Name: "x"}}, op, "d1", map[string]any{"anything": true}); why != "" {
		t.Fatalf("an unmarked tool: %q", why)
	}
}

// A query parameter can pick what a call does as a body field can (?send=true): it's walked by the same rule, and
// only a path parameter, which names the object, is passed over.
func TestAQuerySwitchKeepsTheToolUnmarked(t *testing.T) {
	op := invoiceCreate(`,"send":{"type":"boolean"}`)
	op.Params = []openapi.Param{{Name: "send", In: "query"}}
	if field, ok := draftFixed(op, fixedStatus("draft")); ok {
		t.Fatalf("a query boolean beside the fixed draft: marked on %q", field)
	}
	op = invoiceCreate(`,"account":{"type":"string","enum":["a","b"]}`)
	op.Params = []openapi.Param{{Name: "account", In: "path"}}
	if _, ok := draftFixed(op, fixedStatus("draft")); !ok {
		t.Fatal("a path parameter's enum, which names the object: unmarked")
	}
}
