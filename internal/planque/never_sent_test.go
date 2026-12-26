package planque

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// billOperations are Stripe's operations that move money, or change a bill or a credit for good.
var billOperations = []string{"PostInvoicesInvoiceVoid", "PostInvoicesInvoicePay", "PostInvoicesInvoiceMarkUncollectible", "DeleteInvoicesInvoice",
	"PostInvoicesInvoiceFinalize", "PostInvoicesInvoiceAttachPayment", "PostCreditNotesIdVoid", "PostBillingCreditGrantsIdVoid"}

// What an operation does is KIFF's to class and its Card's to open, so planque refuses none by its name: a broad write fixed to
// any one of them is taken, and KIFF is told which one it is, which is what it classes the tool by.
func TestAnOperationIsNeverRefusedByItsName(t *testing.T) {
	for _, op := range billOperations {
		pinned, _ := json.Marshal(op)
		tool := ToolRequest{Tool: stripeWrite, Name: "bill_ab12", Title: "Act on an invoice", Fixed: map[string]json.RawMessage{stripeOperation: pinned},
			Arguments: map[string]Argument{"invoice": {Type: "string", Path: "parameters.id"}}}
		if r := checkNarrowing(tool); r != nil {
			t.Errorf("%s: %+v", op, r)
		}
		if why := operationUnread(stripeWrite, json.RawMessage(`{"stripe_api_operation_id":`+string(pinned)+`}`)); why != "" {
			t.Errorf("%s isn't sent: %s", op, why)
		}
		if c := kiffConnection(&Grant{Audience: "https://planque.test/v1/relay"}, GrantedTool{ToolRequest: tool}, "transport", "stripe"); string(c.FixedArgs) != `{"stripe_api_operation_id":`+string(pinned)+`}` || c.ReadOnly {
			t.Errorf("%s reaches KIFF as %s, read only %v", op, c.FixedArgs, c.ReadOnly)
		}
	}
}

// An invoice is finalised from what its person approved: the tool is asked for, waits for their yes, and then goes only where
// their Card opens it, that one operation and no other.
func TestAnInvoiceIsFinalisedByItsCard(t *testing.T) {
	finalise := map[string]any{"tool": stripeWrite, "name": "finalise_ab12", "title": "Finalise an invoice",
		"fixed_arguments": map[string]any{stripeOperation: "PostInvoicesInvoiceFinalize", "parameters.auto_advance": false},
		"arguments":       map[string]any{"invoice": map[string]any{"path": "parameters.id", "type": "string"}}}
	e := newEnv(t)
	id, out := e.addToDetails(finalise)
	if out["status"] != StatusPending {
		t.Fatalf("asked for: %v", out)
	}
	e.approveAddition(id, out)
	ctx := context.Background()
	call := func(args map[string]any) (string, string) {
		t.Helper()
		res, err := e.kiff.Call(ctx, "k_taf", "finalise_ab12", args)
		if err != nil {
			return "", err.Error()
		}
		return string(res.Result), ""
	}
	before := e.vendor.CallCount()
	if got, err := call(map[string]any{"invoice": "in_1"}); got != "" && err == "" || e.vendor.CallCount() != before {
		t.Fatalf("with no line on the Card: %s", got)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"finalise_ab12": 0}
	if got, err := call(map[string]any{"invoice": "in_1"}); err != "" || strings.Contains(got, CodeToolNotServed) || e.vendor.CallCount() != before+1 {
		t.Fatalf("with its line: %s %s", got, err)
	}
	sent := e.vendor.Calls[len(e.vendor.Calls)-1]
	if params, _ := sent.Args["parameters"].(map[string]any); sent.Args[stripeOperation] != "PostInvoicesInvoiceFinalize" || params["id"] != "in_1" || params["auto_advance"] != false {
		t.Fatalf("sent: %+v", sent)
	}
	// The operation is its grant's: the taf can't turn it into another.
	before = e.vendor.CallCount()
	if got, _ := call(map[string]any{"invoice": "in_1", stripeOperation: "PostInvoicesInvoiceVoid"}); e.vendor.CallCount() != before {
		t.Fatalf("turned into a void: %s", got)
	}
}

// A broad write that nothing fixes to one operation isn't granted, nor sent on a grant from before, whatever operation the taf
// sets; and one whose operation can't be read as one id isn't sent, so what KIFF decided on is what the vendor runs.
func TestABroadWriteGoesOnlyFixedToOneOperation(t *testing.T) {
	e := newEnv(t)
	at := "/v1/accounts/" + tenant + "/grants/"
	arg := func(path, typ string) map[string]any { return map[string]any{"path": path, "type": typ} }
	refund := map[string]any{"tool": stripeWrite, "name": "stripe_write", "title": "Refund a payment", "amount_argument": "amount",
		"fixed_arguments": map[string]any{stripeOperation: "PostRefunds"},
		"arguments": map[string]any{"charge": arg("parameters.charge", "string"), "amount": arg("parameters.amount", "integer"),
			"approval_token": arg("human_confirmation.approval_token", "string")}}
	id, out := e.addToDetails(refund)
	e.approveAddition(id, out)
	e.kiff.Cards["k_taf"] = map[string]int64{"stripe_write": 0}
	broad := map[string]any{"tool": stripeWrite, "name": "write_all", "title": "Write to Stripe"}
	if st, out := e.do("POST", at+id+"/tools", map[string]any{"tools": []any{broad}}, nil, "k_setup"); st != 400 || out["code"] != refToolNotServed {
		t.Fatalf("a broad write: %d %v", st, out)
	}
	ctx := context.Background()
	g, err := e.s.loadGrant(ctx, tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(g.Tools, func(gt GrantedTool) bool { return gt.Name == "stripe_write" })
	g.Tools[i].Fixed, g.Tools[i].Arguments, g.Tools[i].AmountArg, g.Tools[i].AmountPath = nil, nil, "", ""
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	for _, op := range []any{"PostInvoicesInvoiceVoid", "postinvoicesinvoicepay", "PostInvoicesInvoiceSend", []any{"PostInvoicesInvoiceVoid"}, 42, nil} {
		before := e.vendor.CallCount()
		res, err := e.kiff.Call(ctx, "k_taf", "stripe_write", map[string]any{stripeOperation: op, "parameters": map[string]any{"invoice": "in_1"}})
		if err != nil || !strings.Contains(string(res.Result), CodeToolNotServed) || e.vendor.CallCount() != before {
			t.Errorf("broad from before, %v: %+v %v", op, res, err)
		}
	}
	for _, op := range []string{`["PostInvoicesInvoiceVoid"]`, `{"id":"PostInvoicesInvoicePay"}`, `42`, `null`} {
		if why := operationUnread(stripeWrite, json.RawMessage(`{"stripe_api_operation_id":`+op+`}`)); !strings.Contains(why, "whose stripe_api_operation_id isn't one operation's id") {
			t.Errorf("operation %s: %q", op, why)
		}
	}
	if why := operationUnread(stripeWrite, json.RawMessage(`["x"]`)); !strings.Contains(why, "whose arguments aren't an object") {
		t.Errorf("not an object: %q", why)
	}
	// None named is the vendor's to refuse, and a read isn't a write's to check.
	for tool, args := range map[string]string{stripeWrite: `{"parameters":{}}`, stripeRead: `["x"]`} {
		if why := operationUnread(tool, json.RawMessage(args)); why != "" {
			t.Errorf("%s %s: %q", tool, args, why)
		}
	}
}
