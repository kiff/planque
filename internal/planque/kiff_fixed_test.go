package planque

import (
	"encoding/json"
	"strings"
	"testing"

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
	for _, l := range (&Server{}).relayTools(&Grant{Tools: []GrantedTool{tool}, Request: Request{Server: stripeServer}}) {
		listed = l
	}
	var schema struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	_ = json.Unmarshal(listed.InputSchema, &schema)
	if schema.Properties[stripeOperation]["const"] != stripeListInvoices {
		t.Errorf("listed: %s", listed.InputSchema)
	}
	if _, ok := schema.Properties[stripeContext]; ok {
		t.Errorf("the account is listed: %s", listed.InputSchema)
	}
}

// No operation pinned, a dotted one, or a tool that isn't broad: nothing goes
// to KIFF, and the relay takes nothing back.
func TestOnlyABroadToolsOperationGoesToKIFF(t *testing.T) {
	for name, tool := range map[string]ToolRequest{
		"the details tool":  {Tool: stripeDetails, Name: "details"},
		"an unpinned read":  {Tool: stripeRead, Name: "read"},
		"a pinned author":   {Tool: "create_post", Name: "post", Fixed: map[string]json.RawMessage{"author": json.RawMessage(`"urn:li:person:1"`)}},
		"a dotted pin only": {Tool: "update_sheet", Name: "sheet", Fixed: map[string]json.RawMessage{"values.Status": json.RawMessage(`"done"`)}},
	} {
		if f := tool.kiffFixed(); f != nil {
			t.Errorf("%s: %v", name, f)
		}
		if c := kiffConnection(&Grant{}, GrantedTool{ToolRequest: tool}, "transport", ""); c.FixedArgs != nil {
			t.Errorf("%s: fixed_arguments %s", name, c.FixedArgs)
		}
		args := map[string]any{"author": "urn:li:person:2"}
		if err := tool.takeKIFFFixed(args); err != nil || args["author"] == nil {
			t.Errorf("%s: %v %v", name, err, args)
		}
	}
}
