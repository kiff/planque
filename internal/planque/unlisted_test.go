package planque

import (
	"context"
	"testing"

	"github.com/kiff/planque/internal/store"
)

// The sweep's count takes only live browser grants with no site list, on
// every account, by driver: a grant with sites, an ended one and one that
// isn't a browser grant aren't counted.
func TestCountUnlistedTakesLiveBrowserGrantsWithNoSites(t *testing.T) {
	ctx := context.Background()
	s := &Server{KV: &store.Memory{}}
	put := func(tenant, id, status string, b *BrowserRequest) {
		g := Grant{ID: id, Tenant: tenant, Status: status}
		g.Request.Browser = b
		if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(tenant), SK: skGrant(id)}, g, store.Cond{}); err != nil {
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
	hosted, chrome, done, err := s.countUnlisted(ctx)
	if err != nil || !done || hosted != 2 || chrome != 1 {
		t.Fatalf("hosted %d, chrome %d, whole %v, err %v; want 2, 1, true", hosted, chrome, done, err)
	}
}
