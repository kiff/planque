package planque

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// askSitesOn is the owner's phone asking for sites on g.
func (e *browserEnv) askSitesOn(g *Grant, sites ...string) (int, map[string]any) {
	e.t.Helper()
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/sites", map[string]any{"sites": sites}, e.phone, "")
}

// approveSitesOn is the owner's phone signing a site change with sum.
func (e *browserEnv) approveSitesOn(g *Grant, sum string) (int, map[string]any) {
	e.t.Helper()
	return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/sites/approve", map[string]any{"digest": sum}, e.phone, "")
}

func (e *browserEnv) reload(g *Grant) *Grant {
	e.t.Helper()
	g, err := e.s.loadGrant(context.Background(), tenant, g.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return g
}

// A new site list is asked on the phone, and nothing changes until the owner
// signs it: the grant keeps its sites, and a step on a new site is refused.
// The digest the phone signs is digest_v 2 over the grant with the new
// sites and its words, so it covers the list. Once signed, the sites change
// in place: the same grant, tools and Card, and the step goes through.
func TestASiteChangeAppliesInPlaceOnlyOnceSigned(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	tools := slices.Clone(g.Tools)

	st, offer := e.askSitesOn(g, "shop.example", "Other.example ")
	if st != 200 {
		t.Fatalf("ask: %d %v", st, offer)
	}
	if got := offer["sites"]; len(got.([]any)) != 2 || got.([]any)[1] != "other.example" {
		t.Fatalf("the sites asked, as taken: %v", got)
	}
	// The digest is over the request the phone was sent, with the new list in it, and the words shown.
	var request Request
	if err := json.Unmarshal(mustJSON(offer["request"]), &request); err != nil || !slices.Equal(request.Browser.Sites, []string{"shop.example", "other.example"}) {
		t.Fatalf("the offered request's sites: %v (%v)", request.Browser, err)
	}
	if want, _ := asAPhoneDigests(mustJSON(offer["request"]), offer["lang"].(string), offer["text"].(string)); offer["digest"] != want {
		t.Fatalf("the offered digest %v isn't digest_v 2 over its request and words (%s)", offer["digest"], want)
	}
	if !strings.Contains(offer["text"].(string), "other.example") {
		t.Errorf("the words don't name the new site: %q", offer["text"])
	}

	// Waiting: the old list holds, and the view says what waits.
	if _, sc := e.call(e.reload(g), "browse_open", map[string]any{"url": fakes.OtherSite}); code(sc) != browser.CodeSiteNotListed {
		t.Fatalf("a new site opened before the change was signed: %v", sc)
	}
	w := e.reload(g)
	if !slices.Equal(w.Request.Browser.Sites, []string{"shop.example"}) || w.Digest != g.Digest {
		t.Fatalf("the grant changed before it was signed: %v", w.Request.Browser.Sites)
	}
	if v := e.s.view(nil, w); v.SitesChange == nil || len(v.SitesChange.Sites) != 2 {
		t.Errorf("the view doesn't show the change waiting: %+v", v.SitesChange)
	}

	// The grant's own digest, or any other, signs nothing.
	for _, sum := range []string{g.Digest, strings.Repeat("0", 64)} {
		if st, out := e.approveSitesOn(g, sum); st != 409 {
			t.Fatalf("approve with %s: %d %v", sum, st, out)
		}
	}
	if st, out := e.approveSitesOn(g, offer["digest"].(string)); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	w = e.reload(g)
	if w.ID != g.ID || w.Status != StatusConnected || !slices.Equal(w.Request.Browser.Sites, []string{"shop.example", "other.example"}) || w.SitesChange != nil {
		t.Fatalf("after signing: %s %s %v %+v", w.ID, w.Status, w.Request.Browser.Sites, w.SitesChange)
	}
	if !slices.EqualFunc(w.Tools, tools, func(a, b GrantedTool) bool { return a.Name == b.Name && a.Tool == b.Tool }) {
		t.Errorf("the tools changed: %v, were %v", w.Tools, tools)
	}
	if w.SitesApproval == nil || w.SitesApproval.Text != offer["text"] {
		t.Errorf("the receipt isn't the words signed: %+v", w.SitesApproval)
	}
	// The grant's own approval is kept, with the KIFF profile digests it signed.
	if w.Approval == nil || w.Approval.Body != g.Approval.Body || !strings.Contains(w.Approval.Body, "kiff_profile") {
		t.Errorf("the grant's approval changed: %+v", w.Approval)
	}
	if _, sc := e.call(w, "browse_open", map[string]any{"url": fakes.OtherSite}); code(sc) == browser.CodeSiteNotListed {
		t.Errorf("the new site is still refused once signed: %v", sc)
	}
	// Signed once: the same signature again finds nothing waiting.
	if st, _ := e.approveSitesOn(g, offer["digest"].(string)); st != 409 {
		t.Errorf("a second approve: %d", st)
	}
}

// Only the owner's device starts a change: an agent's key, Setup's key or an
// unsigned call is refused, and nothing waits.
func TestOnlyTheOwnersPhoneAsksForASiteChange(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	body := map[string]any{"sites": []string{"other.example"}}
	for _, key := range []string{"", "k_setup"} {
		if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/sites", body, nil, key); st < 400 || st == 404 && out["error"] == nil {
			t.Fatalf("an unsigned ask (key %q): %d %v", key, st, out)
		}
	}
	if w := e.reload(g); w.SitesChange != nil {
		t.Fatalf("an unsigned ask left a change waiting: %+v", w.SitesChange)
	}
	// Nor is an approval taken from anyone but the device.
	_, offer := e.askSitesOn(g, "other.example")
	if st, _ := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/sites/approve", map[string]any{"digest": offer["digest"]}, nil, "k_setup"); st < 400 {
		t.Fatalf("an unsigned approve: %d", st)
	}
	if w := e.reload(g); !slices.Equal(w.Request.Browser.Sites, []string{"shop.example"}) {
		t.Fatalf("an unsigned approve changed the sites: %v", w.Request.Browser.Sites)
	}
}

// A change left unsigned lapses after a day: the grant keeps its list, the
// view no longer shows it, and its signature signs nothing.
func TestAnUnsignedSiteChangeLapsesAfterADay(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	_, offer := e.askSitesOn(g, "other.example")
	// A day on: the change's deadline has passed (the phone's own clock stays now, as its signature needs).
	w := e.reload(g)
	if w.SitesChange == nil || w.SitesChange.By.Sub(time.Now()) < sitesChangeTTL-time.Minute {
		t.Fatalf("the change doesn't wait a day: %+v", w.SitesChange)
	}
	w.SitesChange.By = time.Now().Add(-time.Second)
	if err := e.s.saveGrant(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if st, out := e.approveSitesOn(g, offer["digest"].(string)); st != 409 {
		t.Fatalf("a lapsed change signed: %d %v", st, out)
	}
	w = e.reload(g)
	if !slices.Equal(w.Request.Browser.Sites, []string{"shop.example"}) {
		t.Fatalf("a lapsed change applied: %v", w.Request.Browser.Sites)
	}
	if v := e.s.view(nil, w); v.SitesChange != nil {
		t.Errorf("the view still shows a lapsed change: %+v", v.SitesChange)
	}
}

// A second ask replaces the first, so the first's signature signs nothing;
// the list is checked as an ask's is; and only a connected browser grant
// changes in place.
func TestASiteChangeIsCheckedAndASecondAskReplacesTheFirst(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	_, first := e.askSitesOn(g, "other.example")
	_, second := e.askSitesOn(g, "shop.example", "other.example")
	if first["digest"] == second["digest"] {
		t.Fatal("two lists, one digest")
	}
	if st, _ := e.approveSitesOn(g, first["digest"].(string)); st != 409 {
		t.Fatalf("the replaced change signed: %d", st)
	}
	for _, sites := range [][]string{nil, {"10.0.0.1"}, {"shop.example"}, {"https://shop.example/x"}} {
		if st, out := e.askSitesOn(g, sites...); st != 400 && st != 409 {
			t.Errorf("sites %v: %d %v", sites, st, out)
		}
	}
	many := make([]string, maxSites+1)
	for i := range many {
		many[i] = "s" + string(rune('a'+i)) + ".example"
	}
	if st, _ := e.askSitesOn(g, many...); st != 400 {
		t.Errorf("%d sites: %d", len(many), st)
	}
	pending := e.connectUnapproved(t)
	if st, _ := e.askSitesOn(pending, "other.example"); st != 409 {
		t.Errorf("a grant not yet approved: %d", st)
	}
}

// On the owner's own Chrome, a site change is signed twice, as its approval
// was: the digest, and the phone's signature over the new sites for that
// Chrome (tafs-chrome/sites/v1). Without the second, nothing changes; with
// it, the grant carries the new signature, which planque relays on each
// step.
func TestASiteChangeOnTheOwnersChromeNeedsItsSitesSignedAgain(t *testing.T) {
	c := newChromeRig(t)
	g := c.grant(t)
	old := g.ChromeSitesSig
	st, offer := c.askSitesOn(g, "shop.example", "other.example")
	if st != 200 {
		t.Fatalf("ask: %d %v", st, offer)
	}
	if st, out := c.approveSitesOn(g, offer["digest"].(string)); st != 409 {
		t.Fatalf("approved without the Chrome's sites signed: %d %v", st, out)
	}
	if w := c.reload(g); !slices.Equal(w.Request.Browser.Sites, []string{"shop.example"}) || w.ChromeSitesSig != old {
		t.Fatalf("changed without the Chrome's sites signed: %v", w.Request.Browser.Sites)
	}
	sig := strings.Repeat("N", 86)
	if st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/sites/approve", map[string]any{"digest": offer["digest"], "chrome_sites_sig": sig}, c.phone, ""); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	w := c.reload(g)
	if !slices.Equal(w.Request.Browser.Sites, []string{"shop.example", "other.example"}) || w.ChromeSitesSig != sig || w.ChromeSitesCarried != "" {
		t.Fatalf("after signing: %v, sig %q", w.Request.Browser.Sites, w.ChromeSitesSig)
	}
}

// A grant asked before a site list was required lists none, and opens
// nothing now. It takes a list in place, as any other: asked and signed on
// the phone, the same grant and tools, and it opens the listed sites. Its
// events say it listed none before and which sites it adds.
func TestAGrantWithNoSitesTakesAListInPlace(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	tools := slices.Clone(g.Tools)
	// As it was stored before the ask required sites.
	old := withSites(g, nil)
	old.Request.Browser.Sites, old.Request.Browser.PageHosts = nil, nil
	old.VendorName = browserVendorName(old.Request.Browser)
	if err := e.s.saveGrant(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	g = e.reload(g)
	if len(g.Request.Browser.Sites) != 0 {
		t.Fatalf("the grant still lists sites: %v", g.Request.Browser.Sites)
	}
	if _, sc := e.call(g, "browse_open", map[string]any{"url": fakes.ShopItem}); code(sc) != CodeSitesUnsafe {
		t.Fatalf("a grant with no site list opened a page: %v", sc)
	}

	st, offer := e.askSitesOn(g, "shop.example")
	if st != 200 {
		t.Fatalf("ask: %d %v", st, offer)
	}
	if w := e.reload(g); len(w.Request.Browser.Sites) != 0 || w.SitesChange == nil {
		t.Fatalf("the grant changed before it was signed: %v %+v", w.Request.Browser.Sites, w.SitesChange)
	} else if last := w.Events[len(w.Events)-1].What; !strings.Contains(last, "listed no site before") || !strings.Contains(last, "adds shop.example") {
		t.Errorf("the ask's event: %q", last)
	}
	if st, out := e.approveSitesOn(g, offer["digest"].(string)); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	w := e.reload(g)
	if w.ID != g.ID || w.Status != StatusConnected || !slices.Equal(w.Request.Browser.Sites, []string{"shop.example"}) || w.VendorName != "shop.example" {
		t.Fatalf("after signing: %s %s %v %q", w.ID, w.Status, w.Request.Browser.Sites, w.VendorName)
	}
	if !slices.EqualFunc(w.Tools, tools, func(a, b GrantedTool) bool { return a.Name == b.Name && a.Tool == b.Tool }) {
		t.Errorf("the tools changed: %v, were %v", w.Tools, tools)
	}
	if last := w.Events[len(w.Events)-1].What; !strings.Contains(last, "listed no site before") || !strings.Contains(last, "adds shop.example") {
		t.Errorf("the change's event: %q", last)
	}
	if _, sc := e.call(w, "browse_open", map[string]any{"url": fakes.ShopItem}); code(sc) == CodeSitesUnsafe || code(sc) == browser.CodeSiteNotListed {
		t.Errorf("the listed site is refused once signed: %v", sc)
	}
}

// A change's events name the sites it adds and removes.
func TestASiteChangesEventsNameTheSitesAddedAndRemoved(t *testing.T) {
	for _, c := range []struct {
		was, now []string
		want     string
	}{
		{[]string{"shop.example"}, []string{"shop.example", "other.example"}, "adds other.example"},
		{[]string{"shop.example", "other.example"}, []string{"other.example"}, "removes shop.example"},
		{[]string{"shop.example"}, []string{"other.example"}, "adds other.example; removes shop.example"},
		{nil, []string{"shop.example"}, "it listed no site before; adds shop.example"},
	} {
		if got := sitesDiff(c.was, c.now); got != c.want {
			t.Errorf("%v → %v: %q, want %q", c.was, c.now, got, c.want)
		}
	}
}
