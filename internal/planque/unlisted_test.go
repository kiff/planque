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
	c, done, due, err := s.countUnlisted(ctx, time.Now().Add(time.Minute))
	if err != nil || !done || !due || c.Hosted != 2 || c.Chrome != 1 {
		t.Fatalf("%+v, whole %v, due %v, err %v; want 2 hosted, 1 chrome, whole", c, done, due, err)
	}
	// Whole: only when the next may start is kept, no cursor and no counts.
	var kept unlistedCount
	if _, err := getDoc(ctx, s.KV, unlistedProgress.PK, unlistedProgress.SK, &kept); err != nil || kept.Cursor != "" || kept.Hosted != 0 || kept.Chrome != 0 || kept.After.IsZero() {
		t.Errorf("kept %+v, err %v; want only the next start", kept, err)
	}
}

// A whole count waits unlistedEvery before the next: the cards' sweep runs
// every few minutes, and never reads the table each time. After that, the
// next count starts from nothing and counts each grant once.
func TestAWholeCountWaitsAnHourBeforeTheNext(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	s := &Server{KV: &store.Memory{}, Now: func() time.Time { return now }}
	putUnlisted(t, s)
	if _, done, _, err := s.countUnlisted(ctx, now.Add(time.Minute)); err != nil || !done {
		t.Fatalf("first count: whole %v, err %v", done, err)
	}
	now = now.Add(unlistedEvery - time.Minute)
	if c, done, due, err := s.countUnlisted(ctx, now.Add(time.Minute)); err != nil || due || done || c.Hosted != 0 {
		t.Fatalf("within the hour: %+v, whole %v, due %v, err %v; want nothing read", c, done, due, err)
	}
	now = now.Add(time.Minute)
	if c, done, due, err := s.countUnlisted(ctx, now.Add(time.Minute)); err != nil || !due || !done || c.Hosted != 2 || c.Chrome != 1 {
		t.Fatalf("an hour on: %+v, whole %v, due %v, err %v; want 2 hosted, 1 chrome again", c, done, due, err)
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
	// Each page read takes a minute: out of time after its first page each
	// run, never before it.
	clock := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return clock }
	s.KV = slowPages{s.KV.(*store.Memory), func() { clock = clock.Add(time.Minute) }}
	sweeps, c, done := 0, unlistedCount{}, false
	for !done && sweeps < 10 {
		var err error
		c, done, _, err = s.countUnlisted(ctx, clock.Add(time.Second))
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

// slowPages is a store whose every page read moves the clock on.
type slowPages struct {
	*store.Memory
	tick func()
}

func (p slowPages) ScanPage(ctx context.Context, prefix, start string, limit int) ([]store.Item, string, error) {
	p.tick()
	return p.Memory.ScanPage(ctx, prefix, start, limit)
}
