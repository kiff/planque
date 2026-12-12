package planque

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/fakes"
)

// A managed tool's read-only mark is kept on the grant as it stood when the
// person approved it. Once planque's own rule stops calling that tool a read
// (a reviewed hold added later, or a word rule tightened), a call to it is
// unproved (managedUnproved reads the rule afresh) and goes only where the
// account asks the Card. So what planque tells the gateway must follow the
// rule as it stands too: the gateway asks only for what isn't read-only, and
// a mark kept from before would let the call through unasked.
func TestAReadMarkKeptFromBeforeAHoldIsNotSentAsReadOnly(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	defs := g.Request.Connector.Tools
	if len(defs) == 0 {
		t.Fatal("no tool on the connection")
	}
	// As kept at approval: read-only. As the rule stands now: not a read.
	defs[0].ReadOnly = true
	if defs[0].Reads() {
		t.Fatalf("%s: the case needs a tool the rule doesn't call a read", defs[0].Slug)
	}
	listed, _, err := e.s.connectorTools(context.Background(), g)
	if err != nil || len(listed) == 0 {
		t.Fatalf("listed: %v %v", listed, err)
	}
	for _, l := range listed {
		if l.Name == defs[0].Alias() && strings.Contains(string(l.Annotations), `"readOnlyHint":true`) {
			t.Errorf("%s is listed read-only although the rule no longer calls it a read", defs[0].Slug)
		}
	}
	gt := GrantedTool{ToolRequest: ToolRequest{Tool: defs[0].Alias(), Name: "reply_ticket", ReadOnly: true}, Connector: &defs[0]}
	if kiffConnection(g, gt, "cred", "desk-demo").ReadOnly {
		t.Errorf("%s is declared read-only although the rule no longer calls it a read", defs[0].Slug)
	}

	// Negative: a tool the rule still calls a read keeps its mark.
	read := connector.Tool{Toolkit: "desk_demo", Slug: "DESK_DEMO_SEARCH", ReadOnly: true}
	if !read.Reads() {
		t.Fatal("the negative case needs a read")
	}
	if !kiffConnection(g, GrantedTool{ToolRequest: ToolRequest{Tool: read.Alias(), Name: "search_tickets", ReadOnly: true}, Connector: &read}, "cred", "desk-demo").ReadOnly {
		t.Error("a tool the rule still calls a read lost its mark")
	}
}

// A grant whose tool was approved, and told to KIFF, as a read that the rule no
// longer calls one isn't sent, even on an account KIFF marks: KIFF holds it as a
// read and wouldn't ask the Card. The same tool approved as a write goes.
// Planted: without staleReadMark in callConnector, the provider runs it.
func TestAToolApprovedAsAReadThatNoLongerIsOneIsntSent(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	e.s.K4All, e.s.KIFFDenyAll = true, true
	ctx := context.Background()
	i := slices.IndexFunc(g.Tools, func(gt GrantedTool) bool { return gt.Name == "reply_ticket" })
	if i < 0 || g.Tools[i].Connector == nil || g.Tools[i].Connector.Reads() {
		t.Fatalf("the case needs reply_ticket as a connector's write: %+v", g.Tools)
	}
	call := func(op string) string {
		args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"` + op + `"}`)
		permit := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: op, Args: args})
		return mustJSONString(e.s.call(ctx, g, "reply_ticket", args, permit))
	}

	// As kept at approval and told to KIFF: a read. Its definition is as the vendor gives it (a change there is
	// refused as a changed tool, which isn't this case).
	g.Tools[i].ReadOnly = true
	before := f.executions
	if got := call("op_stale"); !strings.Contains(got, `"code":"`+CodeOperationChanged+`"`) || !strings.Contains(got, `"sent":false`) || !strings.Contains(got, "no longer counts it as one") {
		t.Errorf("a stale read mark was answered %s", got)
	}
	if f.executions != before {
		t.Error("the provider ran a tool approved as a read that no longer is one")
	}

	// Negative: approved as a write, the same tool goes.
	g.Tools[i].ReadOnly = false
	if got := call("op_write"); strings.Contains(got, CodeOperationChanged) || f.executions == before {
		t.Fatalf("the tool approved as a write wasn't sent: %s", got)
	}
}
