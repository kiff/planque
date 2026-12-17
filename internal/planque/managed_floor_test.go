package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
)

// A managed write is sent, for KIFF to ask the Card about: every account is on
// K4 with KIFF's mark, so planque holds no managed tool for want of either.
func TestAManagedWriteGoesForKIFFToAsk(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_marked"}`)
	permit := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: "op_marked", Args: args})
	before := f.executions
	if got := mustJSONString(e.s.call(context.Background(), g, "reply_ticket", args, permit)); strings.Contains(got, CodeToolNotServed) || f.executions == before {
		t.Fatalf("the write wasn't sent: %s", got)
	}
}
