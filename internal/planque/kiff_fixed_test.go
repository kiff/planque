package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/mcp"
)

// stripeReadPinned is a taf's own Stripe read as a vendor sign-in asks it:
// Stripe's broad stripe_api_read narrowed to one operation, in the
// connection's account, with the page size the taf may set.
func stripeReadPinned(op string) GrantedTool {
	opv, _ := json.Marshal(op)
	return GrantedTool{ToolRequest: ToolRequest{Tool: stripeRead, Name: "list_invoices", ReadOnly: true,
		Fixed:     map[string]json.RawMessage{stripeOperation: opv, stripeContext: json.RawMessage(`"acct_one"`)},
		Arguments: map[string]Argument{"limit": {Type: "integer", Path: "parameters.limit"}}}}
}

// KIFF holds the operation a broad read is narrowed to, so it classes the
// call by it: the registration carries it, and only it.
func TestARegisteredNarrowedReadCarriesItsOperationToKIFF(t *testing.T) {
	c := kiffConnection(&Grant{Audience: "https://planque.test/v1/relay"}, stripeReadPinned(stripeListInvoices), "transport", "stripe")
	if string(c.FixedArgs) != `{"stripe_api_operation_id":"GetInvoices"}` {
		t.Fatalf("fixed_arguments: %s", c.FixedArgs)
	}
	// The account pin stays planque's: it's a vendor pin KIFF signs, not a fixed argument.
	if strings.Contains(string(c.FixedArgs), stripeContext) {
		t.Errorf("the account went to KIFF as a fixed argument: %s", c.FixedArgs)
	}
	b, _ := json.Marshal(c)
	if !strings.Contains(string(b), `"fixed_arguments":{"stripe_api_operation_id":"GetInvoices"}`) {
		t.Errorf("as sent: %s", b)
	}
}

// What KIFF registers is what the relay applies: both read the tool's own
// pin, so KIFF's class and the vendor's operation can't come apart.
func TestWhatKIFFHoldsIsWhatTheVendorGets(t *testing.T) {
	for _, op := range []string{stripeListInvoices, stripeListPayouts} {
		tool := stripeReadPinned(op)
		var held map[string]any
		if err := json.Unmarshal(kiffConnection(&Grant{}, tool, "transport", "stripe").FixedArgs, &held); err != nil {
			t.Fatal(err)
		}
		// KIFF sends its fixed arguments with the call; the relay takes them back, then builds the vendor's body.
		args := map[string]any{"limit": json.Number("3")}
		for k, v := range held {
			args[k] = v
		}
		if err := tool.takeKIFFFixed(args); err != nil {
			t.Fatalf("%s: KIFF's own value refused: %v", op, err)
		}
		body, err := tool.vendorArgs(args)
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		var sent map[string]any
		_ = json.Unmarshal(body, &sent)
		if sent[stripeOperation] != held[stripeOperation] || sent[stripeOperation] != op {
			t.Errorf("%s: KIFF holds %v, the vendor gets %v", op, held[stripeOperation], sent[stripeOperation])
		}
	}
}

// A pin KIFF holds at another value than planque's own (the grant's operation
// changed after the tool was registered, or a stale registration) is
// refused, never relayed with planque's value: KIFF would have classed one
// operation and the vendor run another.
func TestAPinKIFFHoldsAtAnotherValueIsRefused(t *testing.T) {
	tool := stripeReadPinned(stripeListPayouts)
	args := map[string]any{stripeOperation: stripeListInvoices, "limit": json.Number("3")}
	err := tool.takeKIFFFixed(args)
	if err == nil || !strings.Contains(err.Error(), "fixed by the grant") {
		t.Fatalf("a stale pin: %v", err)
	}
	if _, still := args[stripeOperation]; !still {
		t.Errorf("the refused pin was taken out")
	}
	// Left in, the narrowed tool's own check refuses it too: an argument the grant doesn't name.
	if _, err := tool.vendorArgs(args); err == nil {
		t.Errorf("the stale pin would have been relayed")
	}
	// Not sent at all (a registration from before KIFF held pins): planque's own pin goes, as before.
	args = map[string]any{"limit": json.Number("3")}
	if err := tool.takeKIFFFixed(args); err != nil {
		t.Fatal(err)
	}
	if body, _ := tool.vendorArgs(args); !strings.Contains(string(body), `"stripe_api_operation_id":"GetPayouts"`) {
		t.Errorf("planque's own pin: %s", body)
	}
}

// The relay lists the pin as one of the tool's arguments at its one value, so
// KIFF can hold it (its fixed arguments must be the tool's), and lists
// nothing new for any other tool.
func TestTheRelayListsThePinAtItsOneValue(t *testing.T) {
	tool := stripeReadPinned(stripeListInvoices)
	tool.InputSchema = tool.schemaOver(nil)
	var listed mcp.Tool
	for _, l := range (&Server{}).relayTools(context.Background(), &Grant{Tools: []GrantedTool{tool}, Request: Request{Server: stripeServer}}) {
		listed = l
	}
	var schema struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	_ = json.Unmarshal(listed.InputSchema, &schema)
	if schema.Properties[stripeOperation]["const"] != stripeListInvoices {
		t.Errorf("listed: %s", listed.InputSchema)
	}
	// KIFF holds a fixed argument only where the schema it reads types it a
	// string ("type", as its CheckRelayFixed reads it; a bare const is
	// refused): typed so, the tool's registration and its refresh both keep
	// the operation. Fails when the pin is listed as a bare const.
	if schema.Properties[stripeOperation]["type"] != "string" {
		t.Errorf("the pin isn't typed a string, so KIFF refuses it: %s", listed.InputSchema)
	}
	if _, ok := schema.Properties[stripeContext]; ok {
		t.Errorf("the account is listed: %s", listed.InputSchema)
	}
}

// No operation pinned, a dotted one, or a tool that isn't broad: nothing goes
// to KIFF, and the relay takes nothing back.
func TestOnlyABroadToolsOperationGoesToKIFF(t *testing.T) {
	for name, asked := range map[string]ToolRequest{
		"the details tool":  {Tool: stripeDetails, Name: "details"},
		"an unpinned read":  {Tool: stripeRead, Name: "read"},
		"a pinned author":   {Tool: "create_post", Name: "post", Fixed: map[string]json.RawMessage{"author": json.RawMessage(`"urn:li:person:1"`)}},
		"a dotted pin only": {Tool: "update_sheet", Name: "sheet", Fixed: map[string]json.RawMessage{"values.Status": json.RawMessage(`"done"`)}},
	} {
		tool := GrantedTool{ToolRequest: asked}
		if f := tool.kiffFixed(); f != nil {
			t.Errorf("%s: %v", name, f)
		}
		if c := kiffConnection(&Grant{}, tool, "transport", ""); c.FixedArgs != nil {
			t.Errorf("%s: fixed_arguments %s", name, c.FixedArgs)
		}
		args := map[string]any{"author": "urn:li:person:2"}
		if err := tool.takeKIFFFixed(args); err != nil || args["author"] == nil {
			t.Errorf("%s: %v %v", name, err, args)
		}
	}
}

// pinnedReadGrant connects a grant holding a Stripe read narrowed to one
// operation (get_charge, GetChargesCharge) beside the refund, and returns it.
func (e *env) pinnedReadGrant() *Grant {
	e.t.Helper()
	e.enrol()
	read := map[string]any{"tool": stripeRead, "name": "get_charge", "title": "Get charge", "read_only": true,
		"fixed_arguments": map[string]any{stripeOperation: "GetChargesCharge"},
		"arguments":       map[string]any{"charge": map[string]any{"path": "parameters.id", "type": "string", "required": true}}}
	refund := map[string]any{"tool": "create_refund", "title": "Refund a charge", "name": "create_refund", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{refund, read}}, nil, "k_setup")
	if st != 201 {
		e.t.Fatalf("request: %d %v", st, out)
	}
	if st, done := e.approveAndSignIn(out["id"].(string), out["digest"].(string)); st != 200 || done["status"] != StatusConnected {
		e.t.Fatalf("confirm: %d %v", st, done)
	}
	g, err := e.s.loadGrant(context.Background(), tenant, out["id"].(string))
	if err != nil {
		e.t.Fatal(err)
	}
	return g
}

// readThroughKIFF calls get_charge through the relay as KIFF's gateway does:
// with the fixed arguments KIFF holds for it, at the value given, under a
// permit over exactly those arguments. It returns the relay's answer and the
// vendor's reads it made.
func (e *env) readThroughKIFF(g *Grant, op, pin string) (string, []fakes.VendorCall) {
	e.t.Helper()
	c, ok := e.kiff.Connection(tenant, "get_charge")
	if !ok {
		e.t.Fatal("get_charge is not registered with KIFF")
	}
	args := map[string]any{"charge": "ch_1", stripeOperation: pin, IdempotencyArg: op}
	permit := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "get_charge", Sub: "agt_taf", Op: op, Args: mustJSON(args)})
	reads, calls := len(e.vendor.Reads), e.vendor.CallCount()
	b, _ := json.Marshal(args)
	res, err := e.kiff.Forward(context.Background(), c, b, permit)
	if err != nil {
		e.t.Fatalf("forward: %v", err)
	}
	// The relay has answered, so what the vendor got is all in. A read is
	// one of its reads, never one of its calls. planque's own read of the
	// operation's fields at the read's first call (stripe_api_details), and of
	// the account's mode where it isn't known, are planque's, not the taf's:
	// what the taf sent is the rest.
	if e.vendor.CallCount() != calls {
		e.t.Fatalf("a read reached the vendor as a call: %+v", e.vendor.Calls[calls:])
	}
	var sent []fakes.VendorCall
	for _, r := range e.vendor.Reads[reads:] {
		if r.Tool != stripeDetails && r.Tool != stripeAccountsTool {
			sent = append(sent, r)
		}
	}
	return string(res), sent
}

// Through the relay's call: KIFF forwards the pin it holds with the call, and
// the relay takes it back and sends the vendor one call, at the grant's own
// operation. Without the relay taking it, the pin would be an argument the
// grant doesn't name, and every read KIFF classes by it would be refused.
func TestTheRelayTakesKIFFsPinAndSendsItOnce(t *testing.T) {
	e := newEnv(t)
	g := e.pinnedReadGrant()
	if c, _ := e.kiff.Connection(tenant, "get_charge"); !strings.Contains(string(mustJSON(c)), "GetChargesCharge") {
		t.Fatalf("KIFF doesn't hold the read's operation: %+v", c)
	}
	out, sent := e.readThroughKIFF(g, "op_read", "GetChargesCharge")
	if strings.Contains(out, `"sent":false`) || len(sent) != 1 {
		t.Fatalf("the read at its pin: %s, vendor reads %+v", out, sent)
	}
	if sent[0].Tool != stripeRead || sent[0].Args[stripeOperation] != "GetChargesCharge" {
		t.Fatalf("the vendor got %+v", sent[0])
	}
	if p, _ := sent[0].Args["parameters"].(map[string]any); p["id"] != "ch_1" {
		t.Fatalf("the read's own argument: %+v", sent[0].Args)
	}
	// Asked before its person signed in, it pins no account and no mode: the call takes the connection's own.
	if sent[0].Args[stripeContext] != e.vendor.Account || sent[0].Args[stripeLivemode] != false {
		t.Fatalf("where it acts: %+v", sent[0].Args)
	}
}

// Through the relay's call: a pin KIFF holds at another operation than the
// grant's is refused arguments_refused, by the fixed-argument check itself,
// and nothing reaches the vendor.
func TestTheRelayRefusesAnotherPinBeforeTheVendor(t *testing.T) {
	e := newEnv(t)
	g := e.pinnedReadGrant()
	out, sent := e.readThroughKIFF(g, "op_stale", stripeListPayouts)
	if !strings.Contains(out, `"code":"`+CodeArgumentsRefused+`"`) || !strings.Contains(out, `"sent":false`) || len(sent) != 0 {
		t.Fatalf("another pin: %s, vendor reads %+v", out, sent)
	}
	if !strings.Contains(out, "is fixed by the grant to") {
		t.Fatalf("refused, but not by the fixed-argument check: %s", out)
	}
	if rec := e.opRecord(g, "op_stale"); rec.State != OpNotSent {
		t.Fatalf("the op's record: %+v", rec)
	}
}

// A broad tool whose operation is pinned by a dotted argument keeps the pin
// planque's alone: KIFF holds a fixed argument by its top-level name, so a
// nested one can't be classed, signed or taken back at its value. The same
// describer with a top-level name sends its pin to KIFF, so the dot is what
// keeps it out.
func TestADottedOperationPinStaysPlanques(t *testing.T) {
	saved := describers
	t.Cleanup(func() { describers = saved })
	for opArg, toKIFF := range map[string]bool{"operation": true, "request.operation": false} {
		describers = []describer{{Tool: "vendor_details", OpArg: opArg, Params: "parameters", Reads: []string{"vendor_read"}}}
		tool := GrantedTool{ToolRequest: ToolRequest{Tool: "vendor_read", Name: "list_orders", ReadOnly: true,
			Fixed: map[string]json.RawMessage{opArg: json.RawMessage(`"ListOrders"`)}}}
		f := tool.kiffFixed()
		if got := f != nil; got != toKIFF {
			t.Errorf("%s: sent to KIFF %v, want %v (%s)", opArg, got, toKIFF, f)
		}
		if c := kiffConnection(&Grant{}, tool, "transport", ""); (c.FixedArgs != nil) != toKIFF {
			t.Errorf("%s: fixed_arguments %s", opArg, c.FixedArgs)
		}
		args := map[string]any{opArg: "DeleteOrders"}
		if err := tool.takeKIFFFixed(args); (err != nil) != toKIFF {
			t.Errorf("%s: another value taken back: %v", opArg, err)
		}
	}
}
