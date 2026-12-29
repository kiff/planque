package browserworker

import (
	"encoding/json"
	"log/slog"
	"net/url"
	"strings"

	"github.com/kiff/planque/internal/browser"
)

// A page's own POST. Many a page asks its own site for what it shows by a
// POST: rates, a timetable, a list's rows. Nobody did anything on that site
// yet, so nothing of the agent's or its person's can be in what it asks, and
// opening the page is what was allowed. So its script's POST goes on, until
// the first act there: a step, a view act or the person's own input in the
// live view.
//
// From that act on every send to that site is the fence's again (fence.go),
// on each of its pages until the session ends: a page may keep what was
// typed, or a send that was refused, and try it by itself on the next page.
// It's never told by the time, the request's name or its body: a script can
// wait, and a body can be encoded by the page's own code.
//
//   - A site is a registrable domain, so its other hosts count with it.
//   - A site that a kept sign-in is for counts as acted on from the start:
//     its pages ask as the person (browser.Start.NoSignIn).
//   - A page that an act led to counts as acted on, whichever site it's on:
//     what it sends as it opens is what the act did.
//   - It's the main page's script, asking its page's own site over the same
//     scheme, one of the session's sites and never a payment host. A frame's,
//     a worker's, a beacon and a request to another site are the fence's.
//   - The page that asks is told by the request's own Origin, which no script
//     can write, and not by the page that's open: what a page sends as it goes
//     comes once the next one is there, in the same frame.
//   - A form's submit, or any other POST that opens a page, is a send
//     whenever it comes.
func (s *session) pagesOwn(p requestPaused) bool {
	page, untouched := s.c.untouched(s.target)
	if !untouched || !s.asksOwnSite(p, page) {
		return false
	}
	s.log().Info("a page asked its own site by a POST, before anything was done there", slog.String("origin", sendOrigin(page)))
	return true
}

// asksOwnSite: p is the script of page, the tab's own, asking its site by a
// POST.
func (s *session) asksOwnSite(p requestPaused, page *url.URL) bool {
	if page == nil || !strings.EqualFold(p.Request.Method, "POST") {
		return false
	}
	if p.ResourceType != "XHR" && p.ResourceType != "Fetch" || p.FrameID == "" || p.FrameID != s.target {
		return false
	}
	if from := askerOf(p.Request.Headers); from == nil || !sameSite(from, page) {
		return false
	}
	u, err := url.Parse(p.Request.URL)
	if err != nil || !sameSite(u, page) {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return (s.fence.anyHost || listed(host, s.fence.sites)) && !listed(host, paymentHosts)
}

// askerOf is the origin a request says it's from, or nil for one that says
// none, or that its page has none ("null").
func askerOf(headers map[string]string) *url.URL {
	for k, v := range headers {
		if strings.EqualFold(k, "Origin") {
			if u, err := url.Parse(v); err == nil && u.Host != "" {
				return u
			}
			return nil
		}
	}
	return nil
}

// sameSite: a is on b's site, over the same scheme.
func sameSite(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && siteOf(a) == siteOf(b)
}

// siteOf is the site an address is on: its registrable domain, or its host
// where it has none (an address by number, a name of one part). "" for an
// address with no host.
func siteOf(u *url.URL) string {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if site, ok := browser.RegistrableDomain(host); ok {
		return site
	}
	return host
}

// acts is where something was done in a session, kept in the order the
// browser's events came.
type acts struct {
	// page is the page the tab last opened: its main frame, whose id is the
	// tab's.
	page tabPage
	// sites are those something was done on. None is ever taken out.
	sites map[string]bool
	// kept are those that a kept sign-in is for.
	kept map[string]bool
	// short: the page asked its own site for something by itself, and that was
	// held, so it may lack what it asked for (browser.Page.Short).
	short bool
	// led: the next page is one an act may have led to, until an open.
	led bool
}

type tabPage struct {
	ID       string `json:"id"`
	ParentID string `json:"parentId"`
	URL      string `json:"url"`
}

// mark counts the page's site as acted on. It's called with the lock held.
func (a *acts) mark() {
	u, err := url.Parse(a.page.URL)
	if err == nil {
		a.markSite(siteOf(u))
	}
}

func (a *acts) markSite(site string) {
	if site == "" {
		return
	}
	if a.sites == nil {
		a.sites = map[string]bool{}
	}
	a.sites[site] = true
}

// signedIn: the session begins with a cookie of domain, from a sign-in that
// was kept. A page there acts as the person, so its site counts as acted on.
func (c *chrome) signedIn(domain string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	site := siteOf(&url.URL{Host: strings.TrimPrefix(domain, ".")})
	c.acts.markSite(site)
	if c.acts.kept == nil {
		c.acts.kept = map[string]bool{}
	}
	c.acts.kept[site] = true
}

// acted: something is about to be done on the page that's open.
func (c *chrome) acted() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acts.led = true
	c.acts.mark()
}

// opening: the next page is one that's asked for by its address, and not by
// an act on the page before it.
func (c *chrome) opening() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acts.led = false
}

// arrived is a page the tab opened, as the browser says it. It's called with
// the lock held.
func (a *acts) arrived(page tabPage) {
	a.page, a.short = page, false
	if a.led {
		a.mark()
	}
}

// heldBack: a request the fence failed. One that the page's script made to its
// own site by itself leaves the page short; what a step set off is said by
// the step.
func (s *session) heldBack(p requestPaused) {
	page, _ := s.c.untouched(s.target)
	if s.fence.acting.Load() || !s.asksOwnSite(p, page) {
		return
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	s.c.acts.short = true
}

// short says whether the open page lacks what it asked its own site for.
func (c *chrome) short() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.acts.short
}

// untouched is the tab's page, and whether nothing was done on its site.
func (c *chrome) untouched(target string) (*url.URL, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	u, err := url.Parse(c.acts.page.URL)
	if err != nil || c.acts.page.ID != target || siteOf(u) == "" {
		return nil, false
	}
	return u, !c.acts.sites[siteOf(u)]
}

// mainFrame is the page a Page.frameNavigated event opened, or false for a
// frame inside a page.
func mainFrame(params json.RawMessage) (tabPage, bool) {
	var p struct {
		Frame tabPage `json:"frame"`
	}
	err := json.Unmarshal(params, &p)
	return p.Frame, err == nil && p.Frame.ParentID == ""
}
