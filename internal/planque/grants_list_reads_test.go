package planque

import (
	"context"
	"fmt"
	"testing"

	"github.com/kiff/planque/internal/store"
)

// The owner's list of grants reads the account's grant records once: what
// it costs grows by one record read for each grant the account has finished
// with, never by two. The account lookup before it reads only the grants
// that still count. The Eval account's list took 17 to 22 s (15 Dec) after
// three weeks of finished grants, read twice by each list.
// Category: reliability
// Attack: an account that ran many connections read every finished grant twice on each list, until the app's read timed out
// Refused: the lookup reads only live grants, and the list's one read is the only read of finished ones
// Plant: lookUpAccounts querying GRANT# again.
func TestTheOwnersListReadsFinishedGrantsOnce(t *testing.T) {
	read := func(finished int) int {
		e, f := newConnectorFixture(t)
		connectConnector(t, e, f)
		kv := &countingKV{KV: e.s.KV}
		e.s.KV = kv
		finishedGrants(t, e.s, finished)
		readGrants(t, e, 0)
		kv.read = 0
		readGrants(t, e, 0)
		return kv.read
	}
	few, many := read(5), read(200)
	if many-few != 195 {
		t.Fatalf("a list read %d items at 5 finished grants and %d at 200: %d more, want 195 (one each)", few, many, many-few)
	}
}

// gettingKV counts the single reads (Get) a route makes.
type gettingKV struct {
	store.KV
	gets int
}

func (g *gettingKV) Get(ctx context.Context, pk, sk string) (store.Item, bool, error) {
	g.gets++
	return g.KV.Get(ctx, pk, sk)
}

// One call deleting finished grants checks no more grants than it deletes
// (and one more, to say more: true): the checks that a grant holds no secret
// are reads of their own, so checking every finished grant before stopping at
// the cap took a 644-grant account past its client's 30 s (15 Dec).
// Category: reliability
// Attack: an account with many finished grants could never be cleaned, each call timing out before it answered
// Refused: a call checks only up to its cap, and the next call carries on
// Plant: the loop checking every finished grant, the cap applied after it.
func TestDeletingFinishedGrantsChecksOnlyUpToTheCap(t *testing.T) {
	old := finishedPerCall
	finishedPerCall = 4
	t.Cleanup(func() { finishedPerCall = old })
	firstCall := func(finished int) int {
		e := newEnv(t)
		e.connect()
		for i := range finished {
			g := &Grant{ID: fmt.Sprintf("grt_done_%d", i), Tenant: tenant, Status: StatusDisconnected, SignedIn: true,
				Request: Request{Tenant: tenant, CatalogEntry: "gmail-key@1"}}
			if err := e.s.saveGrant(context.Background(), g); err != nil {
				t.Fatal(err)
			}
		}
		kv := &gettingKV{KV: e.s.KV}
		e.s.KV = kv
		st, out := e.do("DELETE", "/v1/accounts/"+tenant+"/finished-grants", nil, e.phone, "")
		if st != 200 || out["grants"] != float64(4) || out["more"] != true {
			t.Fatalf("%d finished grants, the first call: %d %v", finished, st, out)
		}
		return kv.gets
	}
	few, many := firstCall(10), firstCall(40)
	if few != many {
		t.Fatalf("the first call read %d items one by one at 10 finished grants and %d at 40: it checked past its cap", few, many)
	}
}

// Grants that still hold a secret never count toward the cap: an account
// whose first finished grants in key order still hold a token has its call
// read past them, delete up to the cap, and say more: true while there's
// more, so the next call isn't stopped at the same place.
// Plant: the break counting skipped grants too (len(drop)+skipped > finishedPerCall).
func TestDeletingFinishedGrantsDoesntCountHeldOnesTowardTheCap(t *testing.T) {
	old := finishedPerCall
	finishedPerCall = 4
	t.Cleanup(func() { finishedPerCall = old })
	e := newEnv(t)
	e.connect()
	ctx := context.Background()
	for i := range 5 {
		id := fmt.Sprintf("grt_aheld_%d", i) // before grt_done_ in key order
		g := &Grant{ID: id, Tenant: tenant, Status: StatusDisconnected, SignedIn: true,
			Request: Request{Tenant: tenant, CatalogEntry: "gmail-key@1"}}
		if err := e.s.saveGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
		if err := e.s.KV.Put(ctx, store.Item{PK: tenantPK(tenant), SK: skToken(id), Ver: 1, Doc: []byte("{}")}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 6 {
		g := &Grant{ID: fmt.Sprintf("grt_done_%d", i), Tenant: tenant, Status: StatusDisconnected, SignedIn: true,
			Request: Request{Tenant: tenant, CatalogEntry: "gmail-key@1"}}
		if err := e.s.saveGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	acct := "/v1/accounts/" + tenant + "/finished-grants"
	for i, want := range []struct {
		grants, skipped float64
		more            bool
	}{{4, 5, true}, {2, 5, false}} {
		st, out := e.do("DELETE", fmt.Sprintf("%s?call=%d", acct, i+1), nil, e.phone, "")
		if st != 200 || out["grants"] != want.grants || out["skipped"] != want.skipped || out["more"] != want.more {
			t.Fatalf("call %d: %d %v, want %v grants, %v skipped, more=%v", i+1, st, out, want.grants, want.skipped, want.more)
		}
	}
}
