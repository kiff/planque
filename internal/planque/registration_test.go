package planque

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/store"
)

// A grant registered before KIFF read its tools' app, hint and pins is updated in KIFF in place, once: every tool,
// then the grant is stamped, and the next call or read sends nothing. Registering again is never tried, since KIFF
// refuses a name already connected and removing it would drop it from under the owner's Cards.
func TestAnOlderRegistrationIsUpdatedInPlaceOnce(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	e.s.refreshRegistration(ctx, g)
	if e.kiff.Patched != len(g.Tools) {
		t.Fatalf("updated %d tools, want %d", e.kiff.Patched, len(g.Tools))
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration {
		t.Fatalf("not stamped: %+v %v", rec, err)
	}
	now, _ := e.s.loadGrant(ctx, tenant, g.ID)
	if now.ver != g.ver {
		t.Fatalf("the grant's own record was written: version %d, was %d", now.ver, g.ver)
	}
	e.s.refreshRegistration(ctx, now)
	if e.kiff.Patched != len(g.Tools) {
		t.Fatalf("updated again: %d", e.kiff.Patched)
	}
	if got := len(e.kiff.Connections(tenant)); got != len(g.Tools) {
		t.Fatalf("connections %d after the update, want %d: nothing removed or added", got, len(g.Tools))
	}
}

// KIFF refusing an update for good (it never lowers a tool's class) is final for the tool: one PATCH, stamped, and no
// later call sends another.
func TestARefusedUpdateIsSentOnce(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.kiff.RefusePatch = 409
	for range 3 {
		e.s.refreshRegistration(context.Background(), g)
	}
	if e.kiff.PatchTries != len(g.Tools) {
		t.Fatalf("%d PATCHes for %d tools over three calls, want one each", e.kiff.PatchTries, len(g.Tools))
	}
	var rec registrationRecord
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration {
		t.Fatalf("not stamped after a final refusal: %+v, %v", rec, err)
	}
}

// A transient failure (KIFF down) leaves the older version and waits registrationRetry: calls within it send
// nothing, and the first after it tries again.
func TestATransientFailureWaitsBeforeTryingAgain(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.kiff.RefusePatch = 503
	e.s.refreshRegistration(context.Background(), g)
	e.s.refreshRegistration(context.Background(), g)
	if e.kiff.PatchTries != len(g.Tools) {
		t.Fatalf("%d PATCHes within the wait, want %d", e.kiff.PatchTries, len(g.Tools))
	}
	e.kiff.RefusePatch = 0
	later := time.Now().Add(registrationRetry + time.Minute)
	e.s.Now = func() time.Time { return later }
	e.s.refreshRegistration(context.Background(), g)
	var rec registrationRecord
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration || e.kiff.Patched != len(g.Tools) {
		t.Fatalf("after the wait: %+v, %v, %d updated", rec, err, e.kiff.Patched)
	}
}

// A tool KIFF says isn't the relay's to update (403) is said once: the grant is stamped, so no call asks again.
func TestAnUpdateThatIsntOursIsNotAskedAgain(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.kiff.RefusePatch = 403
	e.s.refreshRegistration(context.Background(), g)
	var rec registrationRecord
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration {
		t.Fatalf("not stamped after 403: %+v, %v", rec, err)
	}
}

// A narrowed read registered before planque sent KIFF its operation gets it in place, from the grant's own approved
// pin, never from a call: the refresh reads only the stored grant. A tool with no narrowed operation sends none, and
// a tool KIFF already holds at another operation is refused for good, never sent another value.
func TestAnOlderNarrowedReadGetsItsApprovedOperationInPlace(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	read := stripeReadPinned(stripeListInvoices)
	g.Tools = append(g.Tools, read)
	// As KIFF holds it, registered before the operation was sent.
	e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: read.Name, Tool: read.Name, URL: g.Audience}})
	// Its grant was stamped by the update that sent app, hint and pins only: that stamp is older now.
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.s.refreshRegistration(ctx, g)
	c, _ := e.kiff.Connection(tenant, read.Name)
	if string(c.FixedArgs) != `{"stripe_api_operation_id":"GetInvoices"}` {
		t.Fatalf("KIFF holds %s, want the grant's own operation", c.FixedArgs)
	}
	for _, other := range g.Tools[:len(g.Tools)-1] {
		if c, _ := e.kiff.Connection(tenant, other.Name); c.FixedArgs != nil {
			t.Fatalf("%s: fixed arguments %s sent for a tool with no narrowed operation", other.Name, c.FixedArgs)
		}
	}

	// KIFF already holds another operation for it: refused (409), stamped, and not sent again.
	e2 := newEnv(t)
	g2 := e2.connect()
	payouts := stripeReadPinned(stripeListPayouts)
	g2.Tools = append(g2.Tools, payouts)
	e2.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: payouts.Name, Tool: payouts.Name, URL: g2.Audience,
		FixedArgs: json.RawMessage(`{"stripe_api_operation_id":"GetInvoices"}`)}})
	e2.s.refreshRegistration(ctx, g2)
	tries := e2.kiff.PatchTries
	if c, _ := e2.kiff.Connection(tenant, payouts.Name); string(c.FixedArgs) != `{"stripe_api_operation_id":"GetInvoices"}` {
		t.Fatalf("KIFF's operation changed: %s", c.FixedArgs)
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, e2.s.KV, tenantPK(tenant), skRegistration(g2.ID), &rec); err != nil || rec.Version != kiffRegistration {
		t.Fatalf("a refusal for good isn't stamped: %+v %v", rec, err)
	}
	e2.s.refreshRegistration(ctx, g2)
	if e2.kiff.PatchTries != tries {
		t.Fatalf("asked again: %d PATCHes, was %d", e2.kiff.PatchTries, tries)
	}
}
