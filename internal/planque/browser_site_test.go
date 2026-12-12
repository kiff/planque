package planque

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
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

// A slot keeps only a host and its last page's time: never the address
// of a page, its path or query, or anything else the worker hands back.
// Its key is the host, under its registrable domain.
func TestASlotKeepsOnlyTheHostAndItsTime(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	last := time.Now().Add(-time.Second).UnixMilli()
	w := &pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"www.shop.example": last}, sent: browser.Pace{"www.shop.example": last - 100}}
	s := warmServer(w, &now)
	l := siteSession(t, s, "t_a", []string{"shop.example"}, nil, now.Add(time.Minute))
	sess, err := s.startHosted(ctx, w, l, browser.Start{Grant: "g_a", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeHosted(ctx, sess, l, nil); err != nil {
		t.Fatal(err)
	}
	items, err := s.KV.Query(ctx, pkPacePrefix+"shop.example", "")
	if err != nil || len(items) != 1 || items[0].SK != "www.shop.example" {
		t.Fatalf("the slots: %+v %v", items, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(items[0].Doc, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc) != 1 || int64(doc["last"].(float64)) != last {
		t.Fatalf("the slot holds more than its time: %s", items[0].Doc)
	}
	// The sites' leases are free once it closed, with no wait.
	if rec, end := siteRecord(t, s, "shop.example"); rec.Taken || rec.Lost != 0 || end != 0 {
		t.Fatalf("the site after a close: %+v until %d", rec, end)
	}
}

// A slot never moves earlier: a close's older time for a host leaves a
// later reservation as it is.
func TestASlotNeverMovesEarlier(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	at := time.Now().UnixMilli()
	s.keepSlot(ctx, "shop.example", at)
	s.keepSlot(ctx, "shop.example", at-10_000)
	if got := paceRecord(t, s).Pace["shop.example"]; got != at {
		t.Fatalf("a slot moved from %d to %d", at, got)
	}
}

// slotsDown is a store whose slot writes fail.
type slotsDown struct{ *store.Memory }

func (d slotsDown) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if strings.HasPrefix(it.PK, pkPacePrefix) {
		return errors.New("the store is down")
	}
	return d.Memory.Put(ctx, it, c)
}

// A close whose pace can't all be kept frees its sites as lost: the next
// session on them waits the longest spacing, as after a session that never
// handed back.
func TestAPaceNotKeptIsAPaceLost(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	last := time.Now().Add(-time.Second).UnixMilli()
	w := &pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"shop.example": last}, sent: browser.Pace{"shop.example": last - 100}}
	s := warmServer(w, &now)
	s.KV = slotsDown{&store.Memory{}}
	l := siteSession(t, s, "t_a", []string{"shop.example"}, nil, now.Add(time.Minute))
	sess, err := s.startHosted(ctx, w, l, browser.Start{Grant: "g_a", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeHosted(ctx, sess, l, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, l)
	if _, left, err := s.takeBrowserLease(ctx, "t_b", []string{"shop.example"}, now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) || left < browserPaceSpare-2*time.Second {
		t.Fatalf("the next session after a pace that wasn't kept: %v, %s", err, left)
	}
	now = now.Add(browserPaceSpare + time.Second)
	if _, _, err := s.takeBrowserLease(ctx, "t_b", []string{"shop.example"}, now.Add(time.Minute)); err != nil {
		t.Fatalf("past the longest spacing: %v", err)
	}
}

// With the warm browser on, a session that lists no site is refused, never
// run with no site held: every hosted session lists its sites.
func TestAWarmSessionWithNoSitesIsRefused(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	for _, sites := range [][]string{nil, {}, {" "}} {
		if l, _, err := s.takeBrowserLease(ctx, "t_a", sites, now.Add(time.Minute)); err == nil || errors.Is(err, errBrowserBusy) {
			t.Fatalf("%q: %+v, %v", sites, l, err)
		}
	}
	// The account's own lease was let go with the refusal.
	if _, _, err := s.takeBrowserLease(ctx, "t_a", []string{"shop.example"}, now.Add(time.Minute)); err != nil {
		t.Fatalf("after the refusal: %v", err)
	}
}

// A session is handed only the slots of the hosts it may reach: another
// account's host under the same registrable domain stays out of its pace,
// so one account never learns where another browsed. A host it may reach
// is handed, from whichever account kept it.
func TestASessionIsHandedOnlyTheSlotsItMayReach(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	last := time.Now().Add(-time.Second).UnixMilli()
	w := &pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"b.shop.example": last, "a.shop.example": last - 50}}
	s := warmServer(w, &now)
	l1 := siteSession(t, s, "t_1", []string{"shop.example"}, nil, now.Add(time.Minute))
	one, err := s.startHosted(ctx, w, l1, browser.Start{Grant: "g_1", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeHosted(ctx, one, l1, nil); err != nil {
		t.Fatal(err)
	}
	if items, err := s.KV.Query(ctx, pkPacePrefix+"shop.example", ""); err != nil || len(items) != 2 {
		t.Fatalf("account 1's slots: %+v %v", items, err)
	}
	w.closes = nil
	l2 := siteSession(t, s, "t_2", []string{"a.shop.example"}, nil, now.Add(time.Minute))
	if _, err := s.startHosted(ctx, w, l2, browser.Start{Grant: "g_2", Sites: []string{"a.shop.example"}}); err != nil {
		t.Fatal(err)
	}
	got := w.started[len(w.started)-1]
	if _, leaked := got["b.shop.example"]; leaked || got["a.shop.example"] != last-50 || len(got) != 1 {
		t.Fatalf("account 2, on a.shop.example, was handed %v", got)
	}
	if l2.Sites.Pace["b.shop.example"] != 0 {
		t.Fatalf("account 2's lease holds another account's host: %v", l2.Sites.Pace)
	}
}

// A close never moves a slot earlier: another session kept the host at T
// after this one started, and this one hands back T−10 s. The slot stays
// at T.
func TestACloseNeverMovesAnotherSessionsSlotEarlier(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	at := time.Now().Add(-time.Second).UnixMilli()
	w := &pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"shop.example": at - 10_000}}
	s := warmServer(w, &now)
	l := siteSession(t, s, "t_a", []string{"shop.example"}, nil, now.Add(time.Minute))
	sess, err := s.startHosted(ctx, w, l, browser.Start{Grant: "g_a", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	// Kept by another session meanwhile (a page host this one shares).
	if !s.keepSlot(ctx, "shop.example", at) {
		t.Fatal("the other session's slot wasn't kept")
	}
	if _, err := s.closeHosted(ctx, sess, l, nil); err != nil {
		t.Fatal(err)
	}
	if got := paceRecord(t, s).Pace["shop.example"]; got != at {
		t.Fatalf("the slot moved from %d to %d", at, got)
	}
}

// A session leases at most siteLeasesMost sites: one more is refused
// before any is taken.
func TestMoreSitesThanTheMostAreRefusedWithNoneTaken(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	var many []string
	for i := range siteLeasesMost + 1 {
		many = append(many, "s"+string(rune('a'+i))+".example")
	}
	if _, _, err := s.takeBrowserLease(ctx, "t_a", many, now.Add(time.Minute)); err == nil || errors.Is(err, errBrowserBusy) {
		t.Fatalf("%d sites: %v", len(many), err)
	}
	for _, d := range leaseDomains(many) {
		if _, found, _ := s.KV.Get(ctx, pkSite(d), skSiteLease); found {
			t.Fatalf("%s was leased", d)
		}
	}
	// The most is still taken.
	l, _, err := s.takeBrowserLease(ctx, "t_a", many[:siteLeasesMost], now.Add(time.Minute))
	if err != nil || len(l.Sites.Held) != siteLeasesMost {
		t.Fatalf("%d sites: %v", siteLeasesMost, err)
	}
}

// A health check leases the site it checks: while another account's
// session holds that site, the check doesn't run beside it.
func TestAHealthCheckWaitsForItsSitesLease(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	// The checker stamps each host it loads in res: a stamp is a check that ran.
	c := &pacedChecker{pacedWorker: pacedWorker{contract: browser.PaceContract}, res: browser.Pace{}, loads: []string{"ran.example"}}
	s := warmServer(c, &now)
	held := siteSession(t, s, "t_a", []string{"mail.example"}, nil, now.Add(time.Minute))
	g := &Grant{ID: "g_b", Tenant: "t_b"}
	rec := s.runHealth(ctx, g, "mail.example", HealthPage{URL: "https://mail.example/account", Shows: "Inbox"}, []byte(`{"cookies":[]}`), 0)
	if c.res["ran.example"] != 0 || rec.Verdict != browser.HealthUnknown {
		t.Fatalf("the check ran beside the session on its site: %v %+v", c.res, rec)
	}
	// On another site, the same check runs.
	rec = s.runHealth(ctx, g, "shop.example", HealthPage{URL: "https://shop.example/account", Shows: "Orders"}, []byte(`{"cookies":[]}`), 0)
	if c.res["ran.example"] == 0 {
		t.Fatalf("a check on a free site didn't run: %+v", rec)
	}
	s.dropBrowserLease(ctx, held)
}

// A sign-in view leases its grant's sites: while another account's session
// holds one, the view isn't opened, and no session starts.
func TestASignInViewWaitsForItsGrantsSites(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.BrowserWarm = true
	g := e.connect()
	now := time.Now()
	held, _, err := e.s.takeBrowserLease(context.Background(), "t_other", []string{"shop.example"}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin})
	if st != http.StatusConflict || out["code"] != browser.CodeBrowserBusy || e.b.Sessions != 0 {
		t.Fatalf("a view on a held site: %d %v (sessions %d)", st, out, e.b.Sessions)
	}
	e.s.dropBrowserLease(context.Background(), held)
	// A new ask (the same body again would be a replay).
	if st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin + "?again=1"}); st == http.StatusConflict {
		t.Fatalf("a view once the site was free: %d %v", st, out)
	}
}

// A page host that isn't one of the sites (an image host the pages load
// from) has its slot read too: the next session that may reach it is
// handed its last page's time.
func TestAPageHostsSlotIsHandedOn(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	w := &pacedWorker{contract: browser.PaceContract}
	s := warmServer(w, &now)
	last := time.Now().Add(-time.Second).UnixMilli()
	if !s.keepSlot(ctx, "img.cdnhost.example", last) {
		t.Fatal("the slot wasn't kept")
	}
	l := siteSession(t, s, "t_a", []string{"shop.example"}, []string{"img.cdnhost.example"}, now.Add(time.Minute))
	if _, err := s.startHosted(ctx, w, l, browser.Start{Grant: "g_a", Sites: []string{"shop.example"}, PageHosts: []string{"img.cdnhost.example"}}); err != nil {
		t.Fatal(err)
	}
	if got := w.started[len(w.started)-1]; got["img.cdnhost.example"] != last {
		t.Fatalf("the page host's slot wasn't handed on: %v", got)
	}
}
