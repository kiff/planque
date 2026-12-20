package planque

import (
	"encoding/json"
	"net/http/httptest"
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
