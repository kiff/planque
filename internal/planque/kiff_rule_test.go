package planque

import (
	"context"
	"testing"

	"github.com/kiff/cloud/contract"
)

// What the relay lists for a narrowed read passes KIFF's own rule for fixed
// arguments, read from KIFF's contract module, not from a copy of it: the
// operation planque sends KIFF (kiffFixedJSON) is accepted against the
// schema the relay lists (relayTools), which is the schema KIFF probes at a
// tool's registration and at a refresh. planque's fake KIFF stores fixed
// arguments without this check, so only this test sees KIFF's rule.
//
// Fails when the relay lists the pin in a form KIFF refuses (a bare const,
// another value, a type other than string) or leaves it out.
func TestKIFFsRuleTakesTheOperationTheRelayLists(t *testing.T) {
	for _, op := range []string{stripeListInvoices, "GetPayouts"} {
		tool := stripeReadPinned(op)
		tool.InputSchema = tool.schemaOver(nil)
		listed := (&Server{K4All: true}).relayTools(context.Background(), &Grant{Tools: []GrantedTool{tool}, Request: Request{Server: stripeServer}})
		if len(listed) != 1 {
			t.Fatalf("%s: %d tools listed", op, len(listed))
		}
		fixed := tool.kiffFixedJSON()
		if fixed == nil {
			t.Fatalf("%s: nothing would go to KIFF", op)
		}
		got, why := contract.CheckRelayFixed(fixed, listed[0].InputSchema, IdempotencyArg)
		if why != "" {
			t.Fatalf("%s: KIFF refuses %s against what the relay lists: %s\nlisted: %s", op, fixed, why, listed[0].InputSchema)
		}
		if string(got) != string(fixed) {
			t.Errorf("%s: KIFF keeps %s, planque sent %s", op, got, fixed)
		}
	}
}
