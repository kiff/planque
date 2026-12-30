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
		told := `{"stripe_api_operation_id":` + string(pinned) + `}`
		if h, ok := actHoldOf(tool); ok { // granted only with its field held, and KIFF is told so
			tool.Fixed[h.path], told = h.value, `{"`+h.name+`":"`+h.text+`","stripe_api_operation_id":`+string(pinned)+`}`
		}
		if r := checkNarrowing(tool); r != nil {
			t.Errorf("%s: %+v", op, r)
		}
		if why := operationUnread(stripeWrite, json.RawMessage(`{"stripe_api_operation_id":`+string(pinned)+`}`)); why != "" {
			t.Errorf("%s isn't sent: %s", op, why)
		}
		if c := kiffConnection(&Grant{Audience: "https://planque.test/v1/relay"}, GrantedTool{ToolRequest: tool}, "transport", "stripe"); string(c.FixedArgs) != told || c.ReadOnly {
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
	// None named is the vendor's to refuse, of a write and of a read.
	for _, tool := range []string{stripeWrite, stripeRead} {
		if why := operationUnread(tool, json.RawMessage(`{"parameters":{}}`)); why != "" {
			t.Errorf("%s with none named: %q", tool, why)
		}
	}
}

// Finalising an invoice is granted only with Stripe's own collection held off: left out, held on, given to the taf, or under
// another spelling of the operation, it's refused before its person is asked. KIFF is told the value, and a call that carries
// another one is refused, whoever put it there.
func TestAnInvoiceIsFinalisedOnlyWithItsCollectionOff(t *testing.T) {
	ask := func(op string, more map[string]json.RawMessage, args map[string]Argument) GrantedTool {
		pinned, _ := json.Marshal(op)
		fixed := map[string]json.RawMessage{stripeOperation: pinned}
		for k, v := range more {
			fixed[k] = v
		}
		if args == nil {
			args = map[string]Argument{}
		}
		args["invoice"] = Argument{Type: "string", Path: "parameters.id"}
		return GrantedTool{ToolRequest: ToolRequest{Tool: stripeWrite, Name: "finalise_ab12", Title: "Finalise an invoice", Fixed: fixed, Arguments: args}}
	}
	const finalise = "PostInvoicesInvoiceFinalize"
	off := map[string]json.RawMessage{"parameters.auto_advance": json.RawMessage(`false`)}
	good := ask(finalise, off, nil)
	if r := checkNarrowing(good.ToolRequest); r != nil {
		t.Fatalf("held off: %+v", r)
	}
	for name, bad := range map[string]GrantedTool{
		"left out":               ask(finalise, nil, nil),
		"held on":                ask(finalise, map[string]json.RawMessage{"parameters.auto_advance": json.RawMessage(`true`)}, nil),
		"the word false":         ask(finalise, map[string]json.RawMessage{"parameters.auto_advance": json.RawMessage(`"false"`)}, nil),
		"left to the taf":        ask(finalise, nil, map[string]Argument{"auto_advance": {Type: "boolean", Path: "parameters.auto_advance"}}),
		"a name of the taf's":    ask(finalise, off, map[string]Argument{"auto_advance": {Type: "string", Path: "parameters.description"}}),
		"in small letters":       ask(strings.ToLower(finalise), off, nil),
		"other capitals":         ask("POSTInvoicesInvoiceFinalize", off, nil),
		"a space before it":      ask(" "+finalise, off, nil),
		"another, small letters": ask("postinvoicesinvoicepay", nil, nil),
	} {
		if r := checkNarrowing(bad.ToolRequest); r == nil {
			t.Errorf("%s: granted", name)
		}
	}
	held := good.kiffFixed()
	if string(held["auto_advance"]) != `"false"` || string(held[stripeOperation]) != `"`+finalise+`"` || len(held) != 2 {
		t.Fatalf("KIFF is told %s", held)
	}
	// What KIFF holds as a fixed argument, by its own name or another, isn't told again as a pin: a held call says it once.
	for _, p := range toolPins(&Grant{Request: Request{Server: stripeServer}}, good) {
		if p.Fixed && (p.Path == "parameters.auto_advance" || p.Path == stripeOperation) {
			t.Fatalf("told twice, as a pin at %s", p.Path)
		}
	}
	// KIFF sends what it holds with each call; planque takes it back at that value alone, and sends its own.
	call := map[string]any{"invoice": "in_1", "auto_advance": "false", stripeOperation: finalise}
	if err := good.takeKIFFFixed(call); err != nil {
		t.Fatal(err)
	}
	body, err := good.vendorArgs(call)
	if err != nil || string(body) != `{"parameters":{"auto_advance":false,"id":"in_1"},"stripe_api_operation_id":"`+finalise+`"}` {
		t.Fatalf("%s %v", body, err)
	}
	for _, v := range []any{"true", true, false, ""} {
		if err := good.takeKIFFFixed(map[string]any{"invoice": "in_1", "auto_advance": v}); err == nil {
			t.Errorf("a call that says %v goes on", v)
		}
	}
}
