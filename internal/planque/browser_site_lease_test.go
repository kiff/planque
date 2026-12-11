package planque

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

func reachOf(sites ...string) paceReach { return paceReach{Sites: sites} }

// With the warm browser on, a site is one hosted session's at a time, across
// every account, and sessions on other sites run beside it. A site's
// subdomains are the site: a session on www.shop.example waits for one on
// shop.example.
func TestOneSessionASiteAndOthersBesideIt(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	a, _, err := s.takeBrowserLease(ctx, "t_a", reachOf("shop.example"), now.Add(time.Minute))
	if err != nil || a.Sites == nil || len(a.Sites.Holds) != 1 {
		t.Fatalf("the first session: %+v %v", a, err)
	}
	// Another account, another site: at once.
	b, _, err := s.takeBrowserLease(ctx, "t_b", reachOf("mail.example"), now.Add(time.Minute))
	if err != nil {
		t.Fatalf("another site beside it: %v", err)
	}
	// The same site, as a subdomain, from a third account: waits for the first.
	if _, left, err := s.takeBrowserLease(ctx, "t_c", reachOf("www.shop.example"), now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) || left < 59*time.Second {
		t.Fatalf("the same site's subdomain: %v, %s", err, left)
	}
	// A session reaching both sites, all or none: it takes neither while either is held.
	if _, _, err := s.takeBrowserLease(ctx, "t_d", reachOf("mail.example", "clinic.example"), now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) {
		t.Fatalf("a session on a held site and a free one: %v", err)
	}
	if rec, found := siteRecord(t, s, "clinic.example"); found && rec.Taken {
		t.Fatalf("a refused session left a site it never had taken: %+v", rec)
	}
	// Sites that nest are one: a session on the domain waits for one on its subdomain.
	if _, _, err := s.takeBrowserLease(ctx, "t_e", reachOf("example.net"), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.takeBrowserLease(ctx, "t_f", reachOf("shop.example.net"), now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) {
		t.Fatalf("a subdomain of a held site: %v", err)
	}
	// A page host two sessions share (a bot check) is no site of theirs: both run.
	check := "challenges.botcheck.example"
	if _, _, err := s.takeBrowserLease(ctx, "t_g", paceReach{Sites: []string{"clinic.example"}, PageHosts: []string{check}}, now.Add(time.Minute)); err != nil {
		t.Fatalf("a session with a shared page host: %v", err)
	}
	if _, _, err := s.takeBrowserLease(ctx, "t_h", paceReach{Sites: []string{"bakery.example"}, PageHosts: []string{check}}, now.Add(time.Minute)); err != nil {
		t.Fatalf("a second session with the same page host: %v", err)
	}
	if _, found := siteRecord(t, s, "botcheck.example"); found {
		t.Fatal("a page host's site was taken")
	}
	s.dropBrowserLease(ctx, a)
	s.dropBrowserLease(ctx, b)
	if _, _, err := s.takeBrowserLease(ctx, "t_c", reachOf("www.shop.example"), now.Add(time.Minute)); err != nil {
		t.Fatalf("the site after the first session's lease went: %v", err)
	}
}

// A session's site leases go with its own lease: freed when it ends early,
// not held to the bound its lease was taken for.
func TestASessionsSitesAreFreedWhenItEndsEarly(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	w := &pacedWorker{contract: browser.PaceContract}
	s := warmServer(w, &now)
	a, _, err := s.takeBrowserLease(ctx, "t_a", reachOf("shop.example"), now.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.startHosted(ctx, w, a, browser.Start{Grant: "g_a", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeHosted(ctx, sess, a, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a)
	// A minute in, nine before the lease's bound: the site is free.
	now = now.Add(time.Minute)
	if _, _, err := s.takeBrowserLease(ctx, "t_b", reachOf("shop.example"), now.Add(time.Minute)); err != nil {
		t.Fatalf("the site, its session ended early: %v", err)
	}
	// One that never started frees its sites with nothing lost.
	c, _, err := s.takeBrowserLease(ctx, "t_c", reachOf("mail.example"), now.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, c)
	if rec, _ := siteRecord(t, s, "mail.example"); rec.Taken || rec.Lost != 0 {
		t.Fatalf("a session that never started: %+v", rec)
	}
	if _, _, err := s.takeBrowserLease(ctx, "t_d", reachOf("mail.example"), now.Add(time.Minute)); err != nil {
		t.Fatalf("the site after a session that never started: %v", err)
	}
}

// A site's record holds its own hosts' times and nothing else: never an
// address, a path, another site's host, or a host the session wasn't on.
func TestASitesRecordHoldsOnlyItsHostsTimes(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	last := time.Now().Add(-time.Second).UnixMilli()
	w := &pacedWorker{contract: browser.PaceContract, sent: browser.Pace{"shop.example": last - 100},
		closes: browser.Pace{"shop.example": last, "www.shop.example": last, "shop.example/account/orders": last,
			"https://shop.example/x?y=1": last, "mail.example": last, "other.example": last}}
	s := warmServer(w, &now)
	reach := paceReach{Sites: []string{"shop.example", "mail.example"}}
	l, _, err := s.takeBrowserLease(ctx, "t_a", reach, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.startHosted(ctx, w, l, browser.Start{Grant: "g_a", Sites: reach.Sites})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeHosted(ctx, sess, l, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, l)
	shop, _ := siteRecord(t, s, "shop.example")
	mail, _ := siteRecord(t, s, "mail.example")
	for site, rec := range map[string]browserPaceRecord{"shop.example": shop, "mail.example": mail} {
		for host := range rec.Pace {
			if strings.ContainsAny(host, "/?") || paceSite(host) != site {
				t.Errorf("%s's record holds %q", site, host)
			}
		}
	}
	if shop.Pace["shop.example"] != last || shop.Pace["www.shop.example"] != last || len(shop.Pace) != 2 || mail.Pace["mail.example"] != last || len(mail.Pace) != 1 {
		t.Fatalf("the records: shop %v, mail %v", shop.Pace, mail.Pace)
	}
	if _, found := siteRecord(t, s, "other.example"); found {
		t.Fatal("a site the session never held has a record")
	}
}
