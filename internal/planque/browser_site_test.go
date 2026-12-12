package planque

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// siteSession is a warm-browser session for tenant on sites, started with
// its page hosts, as a hosted call's is.
func siteSession(t *testing.T, s *Server, tenant string, sites, pageHosts []string, until time.Time) *browserLease {
	t.Helper()
	l, _, err := s.takeBrowserLease(context.Background(), tenant, sites, until)
	if err != nil {
		t.Fatalf("%s on %v: %v", tenant, sites, err)
	}
	s.startPace(context.Background(), l, paceReach{Sites: sites, PageHosts: pageHosts})
	return l
}

// Sites that nest take one lease: example.com, www.example.com and
// shop.example.com are all leased as example.com, so two sessions listing
// them never run at once, whichever account each is.
func TestSitesThatNestTakeOneLease(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	a := siteSession(t, s, "t_a", []string{"example.com"}, nil, now.Add(time.Minute))
	for _, site := range []string{"shop.example.com", "WWW.Example.com.", "example.com:8443"} {
		if _, left, err := s.takeBrowserLease(ctx, "t_b", []string{site}, now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) || left < 59*time.Second {
			t.Fatalf("%s while example.com is held: %v, %s", site, err, left)
		}
	}
	// A site under another registrable domain, even one ending the same, is
	// another lease.
	for _, site := range []string{"badexample.com", "example.co.uk"} {
		l, _, err := s.takeBrowserLease(ctx, "t_b", []string{site}, now.Add(time.Minute))
		if err != nil {
			t.Fatalf("%s while example.com is held: %v", site, err)
		}
		s.dropBrowserLease(ctx, l)
	}
	if got := leaseDomains([]string{"shop.example.com", "example.com", "b.example.co.uk", "a.example.co.uk"}); !slices.Equal(got, []string{"example.co.uk", "example.com"}) {
		t.Fatalf("lease keys: %v", got)
	}
	// It started and never handed its pace back: past the longest spacing.
	s.dropBrowserLease(ctx, a)
	now = now.Add(browserPaceSpare + time.Second)
	if _, _, err := s.takeBrowserLease(ctx, "t_b", []string{"shop.example.com"}, now.Add(time.Minute)); err != nil {
		t.Fatalf("after the first session ended: %v", err)
	}
}

// A set of sites is taken in sorted order, and one held midway frees the
// ones already taken before the wait: no session waits holding part of a
// set, so two sessions can't block each other.
func TestASetTakenHalfwayIsFreedBeforeTheWait(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	held := siteSession(t, s, "t_a", []string{"b.example"}, nil, now.Add(time.Minute))
	if _, _, err := s.takeBrowserLease(ctx, "t_b", []string{"c.example", "b.example", "a.example"}, now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) {
		t.Fatalf("a set with a held site: %v", err)
	}
	if rec, end := siteRecord(t, s, "a.example"); rec.Taken || rec.Lost != 0 || end > now.UnixMilli() {
		t.Fatalf("the site taken before the held one wasn't freed: %+v until %d", rec, end)
	}
	if _, found, _ := s.KV.Get(ctx, pkSite("c.example"), skSiteLease); found {
		t.Fatal("a site after the held one was taken")
	}
	// Another account takes the freed site at once.
	if _, _, err := s.takeBrowserLease(ctx, "t_c", []string{"a.example"}, now.Add(time.Minute)); err != nil {
		t.Fatalf("the freed site: %v", err)
	}
	s.dropBrowserLease(ctx, held)
	// A set over the most a connection lists is refused, with nothing taken.
	many := []string{}
	for i := range siteLeasesMost + 1 {
		many = append(many, string(rune('a'+i))+"x.example")
	}
	if _, _, err := s.takeBrowserLease(ctx, "t_d", many, now.Add(time.Minute)); err == nil || errors.Is(err, errBrowserBusy) {
		t.Fatalf("%d sites: %v", len(many), err)
	}
}

// A session's site leases last exactly as long as its own lease on the
// account's browser, and a held send's hand-over moves them with it.
func TestASessionsSitesLastAsLongAsItsLease(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	until := now.Add(time.Minute)
	l := siteSession(t, s, "t_a", []string{"shop.example", "mail.example"}, nil, until)
	for _, d := range []string{"shop.example", "mail.example"} {
		if rec, end := siteRecord(t, s, d); !rec.Taken || end != until.UnixMilli() || rec.Holder == "" || strings.Contains(rec.Holder, "t_a") {
			t.Fatalf("%s's lease: %+v until %d, want until %d", d, rec, end, until.UnixMilli())
		}
	}
	later := now.Add(10 * time.Minute)
	if err := s.holdBrowserLease(ctx, l, later); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"shop.example", "mail.example"} {
		if _, end := siteRecord(t, s, d); end != later.UnixMilli() {
			t.Fatalf("%s's lease after the hold: until %d, want %d", d, end, later.UnixMilli())
		}
	}
	now = until.Add(time.Second)
	if _, _, err := s.takeBrowserLease(ctx, "t_b", []string{"shop.example"}, now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) {
		t.Fatalf("a held send's site, past the call's own lease: %v", err)
	}
}

// Two sessions on different sites run at once, and a page host they share
// is paced by its one slot: the second can't send to it before its spacing
// since the first's page has passed.
func TestTwoSitesSharingAPageHostKeepItsSpacing(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	shared := []string{"assets.cdn.example"}
	a := siteSession(t, s, "t_a", []string{"one.example"}, shared, now.Add(time.Minute))
	b := siteSession(t, s, "t_b", []string{"two.example"}, shared, now.Add(time.Minute))
	if _, err := s.reserveFor(ctx, a, "https://assets.cdn.example/app.js", 5*time.Second); err != nil {
		t.Fatalf("the first session's page there: %v", err)
	}
	wait, err := s.reserveFor(ctx, b, "https://assets.cdn.example/app.js", 5*time.Second)
	if !errors.Is(err, errPaceWait) || wait < 4*time.Second || wait > 5*time.Second {
		t.Fatalf("the second session at once: %v, wait %s", err, wait)
	}
	// Its own site is its own slot.
	if _, err := s.reserveFor(ctx, b, "https://two.example/", 5*time.Second); err != nil {
		t.Fatalf("the second session's own site: %v", err)
	}
}

// A host one session reaches as a page host while another session holds
// its domain's lease is paced by its one slot: whichever sends first, the
// other waits its spacing.
func TestAPageHostUnderAnotherSessionsLeaseIsPacedByItsSlot(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	owner := siteSession(t, s, "t_a", []string{"shop.example"}, nil, now.Add(time.Minute))
	guest := siteSession(t, s, "t_b", []string{"mall.example"}, []string{"static.shop.example"}, now.Add(time.Minute))
	if _, err := s.reserveFor(ctx, guest, "https://static.shop.example/logo.png", 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if wait, err := s.reserveFor(ctx, owner, "https://static.shop.example/", 3*time.Second); !errors.Is(err, errPaceWait) || wait < 2*time.Second {
		t.Fatalf("the lease holder right after the guest's page: %v, wait %s", err, wait)
	}
}

// A reservation keeps only the host, planque's own time and the spacing:
// never the address's path, query, fragment or credentials, and never a
// time from anywhere but planque's clock.
func TestAReservationKeepsOnlyTheHostTheTimeAndTheSpacing(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	before := time.Now().UnixMilli()
	if _, err := s.reservePace(ctx, "https://user:secret@Shop.Example/cart/42?card=4242#pay", 2*time.Second); err != nil {
		t.Fatal(err)
	}
	after := time.Now().UnixMilli()
	items, err := s.KV.Query(ctx, pkPacePrefix+"shop.example", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("the slots: %v %v", items, err)
	}
	if items[0].SK != "shop.example" {
		t.Fatalf("the slot's key: %q", items[0].SK)
	}
	var doc map[string]any
	if err := json.Unmarshal(items[0].Doc, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc) != 2 || doc["gap"] != float64(2) {
		t.Fatalf("the slot holds more than a time and a spacing: %s", items[0].Doc)
	}
	if last := int64(doc["last"].(float64)); last < before || last > after {
		t.Fatalf("the slot's time %d isn't planque's now (%d to %d)", last, before, after)
	}
	for _, word := range []string{"cart", "4242", "secret", "user", "pay"} {
		if strings.Contains(string(items[0].Doc), word) || strings.Contains(items[0].PK, word) {
			t.Fatalf("the slot keeps %q: %s %s", word, items[0].PK, items[0].Doc)
		}
	}
	// A spacing over the longest is the longest; none given is the longest.
	if _, err := s.reservePace(ctx, "https://far.example/", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reservePace(ctx, "far.example", 0); !errors.Is(err, errPaceWait) {
		t.Fatalf("right after a reservation: %v", err)
	}
	if it, _, _ := s.KV.Get(ctx, pkPacePrefix+"far.example", "far.example"); !strings.Contains(string(it.Doc), `"gap":60`) {
		t.Fatalf("an hour's spacing: %s", it.Doc)
	}
	if _, err := s.reservePace(ctx, "javascript:alert(1)", time.Second); err == nil {
		t.Fatal("a reservation for no web page")
	}
}

// A host the session may not reach (a redirect, an embedded page) takes
// the longest spacing, whatever it asks.
func TestAHostOutsideTheSessionTakesTheLongestSpacing(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	l := siteSession(t, s, "t_a", []string{"shop.example"}, []string{"cdn.example"}, now.Add(time.Minute))
	if _, err := s.reserveFor(ctx, l, "https://elsewhere.example/landing", time.Second); err != nil {
		t.Fatal(err)
	}
	if it, _, _ := s.KV.Get(ctx, pkPacePrefix+"elsewhere.example", "elsewhere.example"); !strings.Contains(string(it.Doc), `"gap":60`) {
		t.Fatalf("a host outside the session: %s", it.Doc)
	}
	if _, err := s.reserveFor(ctx, l, "https://www.shop.example/", time.Second); err != nil {
		t.Fatal(err)
	}
	if it, _, _ := s.KV.Get(ctx, pkPacePrefix+"shop.example", "www.shop.example"); !strings.Contains(string(it.Doc), `"gap":1`) {
		t.Fatalf("the session's own site: %s", it.Doc)
	}
}

// Only a live session reserves, one ask at a time: none after its leases
// are freed or lapsed, and none beside one in flight.
func TestOnlyALiveSessionReservesOneAskAtATime(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	l := siteSession(t, s, "t_a", []string{"shop.example"}, nil, now.Add(time.Minute))
	l.Sites.asking.Store(true)
	if _, err := s.reserveFor(ctx, l, "https://shop.example/", time.Second); !errors.Is(err, errPaceWait) {
		t.Fatalf("beside an ask in flight: %v", err)
	}
	l.Sites.asking.Store(false)
	now = now.Add(time.Minute + time.Second)
	if _, err := s.reserveFor(ctx, l, "https://shop.example/", time.Second); err == nil || errors.Is(err, errPaceWait) {
		t.Fatalf("after its lease lapsed: %v", err)
	}
	now = now.Add(-time.Minute)
	s.dropBrowserLease(ctx, l)
	if _, err := s.reserveFor(ctx, l, "https://shop.example/", time.Second); err == nil || errors.Is(err, errPaceWait) {
		t.Fatalf("after its leases were freed: %v", err)
	}
	if _, err := s.reserveFor(ctx, nil, "https://shop.example/", time.Second); err == nil {
		t.Fatal("with no session")
	}
}

// A session that started and never handed its pace back leaves its page
// hosts at the longest spacing, as its sites wait their lease's end plus
// the longest spacing: another site's session waits there too.
func TestALostSessionsPageHostsTakeTheLongestSpacing(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	shared := []string{"assets.cdn.example"}
	a := siteSession(t, s, "t_a", []string{"one.example"}, shared, now.Add(time.Minute))
	s.dropBrowserLease(ctx, a)
	b := siteSession(t, s, "t_b", []string{"two.example"}, shared, now.Add(time.Minute))
	if wait, err := s.reserveFor(ctx, b, "https://assets.cdn.example/", time.Second); !errors.Is(err, errPaceWait) || wait < browserPaceSpare-2*time.Second {
		t.Fatalf("a lost session's page host: %v, wait %s", err, wait)
	}
	if _, left, err := s.takeBrowserLease(ctx, "t_c", []string{"one.example"}, now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) || left < browserPaceSpare-time.Second {
		t.Fatalf("a lost session's site: %v, %s", err, left)
	}
}

// A slot never moves earlier: a close's older time for a host leaves a
// later reservation as it is.
func TestASlotNeverMovesEarlier(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	if _, err := s.reservePace(ctx, "https://shop.example/", time.Second); err != nil {
		t.Fatal(err)
	}
	at := paceRecord(t, s).Pace["shop.example"]
	s.keepSlot(ctx, "shop.example", at-10_000)
	if got := paceRecord(t, s).Pace["shop.example"]; got != at {
		t.Fatalf("a slot moved from %d to %d", at, got)
	}
}
