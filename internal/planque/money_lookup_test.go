package planque

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/kiff"
)

// A money lookup: a tool its vendor marks read-only that KIFF classes money,
// such as stripe_api_read pinned to GetChargesCharge, whose free parameters
// can expand a charge to its receipt link (Setup Eval 50176472157: refused at
// approve as "not read-only"). It's granted as asked, read-only, with KIFF's
// floor kept at money, so its Card opens money. A vendor write KIFF classes
// money is still no read, and neither is a lookup asked as a setup read,
// which the asking agent calls itself.
func TestAMoneyLookupIsGrantedReadOnlyAndKeepsItsMoneyFloor(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ctx := context.Background()
	e.kiff.Classes = map[string]kiff.ToolClass{
		"stripe_api_read":  {Class: "money", Floor: "money"},
		"stripe_api_write": {Class: "money", Floor: "money"},
	}
	listed := []mcpTool{
		{Name: "stripe_api_read", Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
		{Name: "stripe_api_write"},
	}
	g := &Grant{Tenant: tenant, Request: Request{Server: stripeServer}, Audience: "https://relay.example/g1"}
	charge := ToolRequest{Tool: "stripe_api_read", Name: "read_charge", ReadOnly: true,
		Fixed: map[string]json.RawMessage{stripeOperation: json.RawMessage(`"GetChargesCharge"`)}}
	if _, why := granted(g, charge, listed, e.s.requestRead(ctx, g, charge, listed)); why != "" {
		t.Fatalf("a money lookup asked read-only: %s", why)
	}
	write := ToolRequest{Tool: "stripe_api_write", Name: "refund", ReadOnly: true,
		Fixed: map[string]json.RawMessage{stripeOperation: json.RawMessage(`"PostRefunds"`)}}
	if _, why := granted(g, write, listed, e.s.requestRead(ctx, g, write, listed)); why == "" {
		t.Error("a vendor write KIFF classes money was granted as a read")
	}
	setup := charge
	setup.SetupReads = true
	if _, why := granted(g, setup, listed, e.s.requestRead(ctx, g, setup, listed)); why == "" {
		t.Error("a money lookup was granted as a setup read")
	}
	// The catalog keeps KIFF's word: not a read, a money lookup. Asked
	// read-only when adding tools, it's taken; as a setup read, refused.
	cat := catalogOf(listed, e.s.mcpReads(ctx, g, listed), e.s.mcpLookups(ctx, g, listed))
	if cat[0].ReadOnly || !cat[0].MoneyLookup || cat[1].ReadOnly || cat[1].MoneyLookup {
		t.Fatalf("catalog: %+v", cat)
	}
	if !readOnlyAsAsked(charge, cat[0]) || readOnlyAsAsked(setup, cat[0]) || readOnlyAsAsked(write, cat[1]) {
		t.Error("adding tools: a money lookup refused, or a setup read or a write taken as a read")
	}
}
