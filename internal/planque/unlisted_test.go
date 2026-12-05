package planque

import (
	"context"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
)

// The sweep's count takes only live browser grants with no site list, on
// every account, by driver: a grant with sites, an ended one and one that
// isn't a browser grant aren't counted.
func TestCountUnlistedTakesLiveBrowserGrantsWithNoSites(t *testing.T) {
	ctx := context.Background()
	s := &Server{KV: &store.Memory{}}
	putUnlisted(t, s)
	c, done, err := s.countUnlisted(ctx, time.Now().Add(time.Minute))
	if err != nil || !done || c.Hosted != 2 || c.Chrome != 1 {
		t.Fatalf("%+v, whole %v, err %v; want 2 hosted, 1 chrome, whole", c, done, err)
	}
	// Whole, so the next sweep starts again: nothing is kept between them.
	if _, err := getDoc(ctx, s.KV, unlistedProgress.PK, unlistedProgress.SK, &unlistedCount{}); err == nil {
		t.Error("a whole count kept its cursor")
	}
}

// A sweep out of time keeps where it stopped and what it counted, and the
// next carries on from there: a table too large for one sweep is still
// counted whole, each grant once.
func TestCountUnlistedCarriesOnAtTheNextSweep(t *testing.T) {
	ctx := context.Background()
	s := &Server{KV: &store.Memory{}}
	for i := 0; i < unlistedPage*2+5; i++ {
		g := Grant{ID: "g" + string(rune('a'+i%26)) + time.Duration(i).String(), Tenant: "t", Status: StatusConnected}
		g.Request.Browser = &BrowserRequest{}
		if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK("t"), SK: skGrant(g.ID)}, g, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	sweeps, c, done := 0, unlistedCount{}, false
	for !done && sweeps < 10 {
		var err error
		// Out of time after its first page each sweep.
		c, done, err = s.countUnlisted(ctx, time.Now().Add(-time.Second))
		if err != nil {
			t.Fatal(err)
		}
		sweeps++
	}
	if !done || sweeps != 3 || c.Hosted != unlistedPage*2+5 {
		t.Fatalf("after %d sweeps: %+v, whole %v; want %d hosted over 3 sweeps", sweeps, c, done, unlistedPage*2+5)
	}
}

func putUnlisted(t *testing.T, s *Server) {
	t.Helper()
	put := func(tenant, id, status string, b *BrowserRequest) {
		g := Grant{ID: id, Tenant: tenant, Status: status}
		g.Request.Browser = b
		if err := putDoc(context.Background(), s.KV, store.Item{PK: tenantPK(tenant), SK: skGrant(id)}, g, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	put("t1", "g1", StatusConnected, &BrowserRequest{})
	put("t2", "g2", StatusConnected, &BrowserRequest{})
	put("t2", "g3", StatusConnected, &BrowserRequest{Driver: DriverExtension})
	put("t1", "g4", StatusConnected, &BrowserRequest{Sites: []string{"shop.example"}})
	put("t1", "g5", StatusDisconnected, &BrowserRequest{})
	put("t2", "g6", StatusFailed, &BrowserRequest{Driver: DriverExtension})
	put("t3", "g7", StatusConnected, nil)
}
