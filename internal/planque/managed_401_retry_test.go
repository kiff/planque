package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
)

// graph401 is Microsoft Graph's 401 as planque logged it on 17 Dec, passed on by the provider: its generic
// "AuthenticationException", which an expired access token also gets.
const graph401 = `{"data":{"status_code":401,"message":"InvalidAuthenticationToken"},"successful":false,"error":"{\"error\":{\"code\":\"InvalidAuthenticationToken\",\"message\":\"AuthenticationException\"}}"}`

// The vendor answers 401 while the provider still calls the sign-in active: the vendor ran nothing, and the provider
// holds and renews the access, so the call is made once more. Signing out every connection on that sign-in for good
// (Outlook, 17 Dec: a draft refused at 01:00Z on a sign-in whose renewal worked two hours after it was made) is kept
// for a refusal that holds.
// Category: availability
// Attack: one expired access token at the provider ends an owner's sign-in on every connection, for good
// Refused: the call is made once more; the connection stays connected
func TestAVendors401IsTriedOnceMoreBeforeTheSignInEnds(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	first := connectConnector(t, e, f)
	f.executeBodies = []string{graph401}
	args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_exp1"}`)
	permit := e.kiff.Mint(fakes.Permit{Audience: first.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: "op_exp1", Args: args})
	before := f.executions
	got := mustJSONString(e.s.call(ctx, first, "reply_ticket", args, permit))
	if f.executions-before != 2 || !strings.Contains(got, "reply_demo") {
		t.Fatalf("executions %d, the taf read: %s", f.executions-before, got)
	}
	if g, _ := e.s.loadGrant(ctx, tenant, first.ID); g.Status != StatusConnected {
		t.Fatalf("after a 401 the second try got past: %s", g.Status)
	}
}

// Refused again on the second try: the refusal holds, and every connection on the sign-in is signed out, as before.
func TestAVendors401TwiceEndsTheSignIn(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	first := connectConnector(t, e, f)
	f.executeBody = graph401
	args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_exp2"}`)
	permit := e.kiff.Mint(fakes.Permit{Audience: first.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: "op_exp2", Args: args})
	before := f.executions
	e.s.call(ctx, first, "reply_ticket", args, permit)
	if f.executions-before != 2 {
		t.Fatalf("executions %d; want the call and one more", f.executions-before)
	}
	if g, _ := e.s.loadGrant(ctx, tenant, first.ID); g.Status != StatusNeedsReconnect {
		t.Fatalf("after two 401s: %s", g.Status)
	}
}

// Any other refusal (the vendor's 403 on one item) isn't tried again: one call, and the connection stays.
func TestOnlyA401IsTriedAgain(t *testing.T) {
	e, f := newConnectorFixture(t)
	ctx := context.Background()
	first := connectConnector(t, e, f)
	f.executeBody = `{"data":{"status_code":403,"message":"Forbidden"},"successful":false,"error":"Not allowed on this ticket."}`
	args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"op_exp3"}`)
	permit := e.kiff.Mint(fakes.Permit{Audience: first.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: "op_exp3", Args: args})
	before := f.executions
	e.s.call(ctx, first, "reply_ticket", args, permit)
	if f.executions-before != 1 {
		t.Fatalf("executions %d; a 403 is never tried again", f.executions-before)
	}
	if g, _ := e.s.loadGrant(ctx, tenant, first.ID); g.Status != StatusConnected {
		t.Fatalf("after a 403: %s", g.Status)
	}
}
