package planque

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/browserworker"
	"github.com/kiff/planque/internal/store"
)

// The warm browser (Server.BrowserWarm). The hosted worker serves one
// session in a task's life, and it keeps each site's spacing (its
// robots.txt crawl-delay, at least the agent's least gap) in the task's
// memory. With one task, a fresh task waits out the longest spacing before
// its first session (browserworker.Server.NotBefore), so the spacing holds
// from one task to the next. A second task, kept warm, would take the next
// session long after its own start, maybe on the same site, before that
// site's spacing has passed. So with the warm browser on:
//
//   - One hosted session runs at a time on a site, across every account: a
//     lease per site (BROWSERSITE#<site> / LEASE), taken beside the
//     account's (and, like it, lapsing by itself if never freed). A site is
//     a registrable domain, so a site and its subdomains are one. A session
//     takes every site it may reach (its sites and page hosts, at most
//     maxSites), all or none, in the sites' order, and holds them for its own
//     lease on the account's browser: sessions on other sites run beside it.
//   - Each session starts with the pace the sessions before it closed with
//     on its sites, whichever task served them, and closes with its own:
//     planque keeps each site's on that site's record. Only a session's
//     close answer, from planque's own call to the worker, writes it.
//   - planque checks that pace against its own record of the hosts it sent
//     the session to (browser.Paced.Sent): a host the pace leaves out, or
//     names at a time before planque's call that first loaded a page
//     there, counts as
//     lost, and the next session waits the longest spacing there.
//   - A session that never handed its pace back (a task that ended, a close
//     that failed, a planque that stopped) leaves its sites' records taken:
//     the next session on each waits until that lease's end plus the longest
//     spacing, as a fresh task does today.
//   - A site's record is every account's, and stays in planque. It holds, for
//     each of the site's hosts, its last page's time and nothing else: never
//     an address, a path or a page's words. A session is handed only the
//     hosts it may reach itself, and planque keeps from its close only those
//     hosts and the ones it sent it to: a task never learns which sites
//     another account's sessions went to, and can't fill a record with hosts
//     of its own choosing. The spacing itself stays one for every account, as
//     a site's crawl-delay is asked of the agent.

// A site's lease's key.
const (
	pkBrowserSitePrefix = "BROWSERSITE#"
	skBrowserSiteLease  = "LEASE"
	browserPaceSpare    = browserworker.MaxCrawlDelay
)

func pkBrowserSite(site string) string { return pkBrowserSitePrefix + site }

// browserPaceRecord is a site's lease's record.
type browserPaceRecord struct {
	// Pace is each of the site's hosts' last page, as the last session to
	// close handed it on, with planque's lost hosts moved later.
	Pace browser.Pace `json:"pace,omitempty"`
	// Taken: a session holds the lease and hasn't handed its pace back. On
	// a lease that lapsed, its pace is lost.
	Taken bool `json:"taken,omitempty"`
	// Lost is when the last session ended without handing its pace back
	// (Unix ms): the next one waits browserPaceSpare past it.
	Lost int64 `json:"lost,omitempty"`
}

// siteHold is one site's lease, as a session holds it.
type siteHold struct {
	Site string `json:"site"`
	Ver  int64  `json:"ver"`
	// Pace is the site's pace as the session took it.
	Pace browser.Pace `json:"pace,omitempty"`
	// Kept: the session's pace for the site was handed back and the lease freed.
	Kept bool `json:"kept,omitempty"`
}

// siteLeases is one hosted session's hold on the warm browser's sites: kept
// with the account's lease (browserLease.Sites), in the sign-in view's
// record too.
type siteLeases struct {
	Holds []siteHold `json:"holds,omitempty"`
	// Pace is what the session starts with: every held site's, together.
	Pace browser.Pace `json:"pace,omitempty"`
	// Started: the session was asked to start, so a browser may have run.
	Started bool `json:"started,omitempty"`
	// Reach is what the session may reach, set when it starts: the only
	// hosts it's handed, and (with those planque sent it to) the only ones
	// kept from its close.
	Reach paceReach `json:"reach,omitempty"`
}

// paceSite is the site a host (or a pace's key, a host with a port other
// than the scheme's own) is paced under: its registrable domain, or the
// host itself when it has none (an address, a name with no public suffix).
func paceSite(key string) string {
	host, _, err := net.SplitHostPort(key)
	if err != nil {
		host = key
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if d, ok := browser.RegistrableDomain(host); ok {
		return d
	}
	return host
}

// sites is the sites a session takes: each granted site's registrable
// domain, once, in order, so sites that nest (shop.example.com in
// example.com) are one. Page hosts aren't taken: they're what a page loads
// (images, scripts, a bot check), never pages the session opens, at the
// page's own rate, and a shared one (a CDN, a bot check) is built for many
// browsers at once. Taking them would queue every session behind every other
// on the hosts most sites share. A page host on a granted site is that
// site's, so it's held with it.
func (r paceReach) sites() []string {
	var out []string
	for _, h := range r.Sites {
		if site := paceSite(h); site != "" && !slices.Contains(out, site) {
			out = append(out, site)
		}
	}
	slices.Sort(out)
	return out
}

// paceReach is the hosts a session may reach: its sites, each with its
// subdomains, and its page hosts, exactly.
type paceReach struct {
	Sites     []string `json:"sites,omitempty"`
	PageHosts []string `json:"page_hosts,omitempty"`
}

// has says the pace's host (browser.PaceKey: a host, with a port other than
// the scheme's own) is one the session may reach. With no sites, none is.
func (r paceReach) has(key string) bool {
	host, _, err := net.SplitHostPort(key)
	if err != nil {
		host = key
	}
	host = strings.ToLower(host)
	for _, s := range r.Sites {
		s = strings.ToLower(s)
		if s != "" && (host == s || strings.HasSuffix(host, "."+s)) {
			return true
		}
	}
	for _, h := range r.PageHosts {
		if h != "" && host == strings.ToLower(h) {
			return true
		}
	}
	return false
}

// within is p's hosts that r reaches.
func (r paceReach) within(p browser.Pace) browser.Pace {
	out := browser.Pace{}
	for host, ms := range p {
		if r.has(host) {
			out[host] = ms
		}
	}
	return out
}

// takeSiteLeases holds every site reach reaches until until, all or none,
// or answers errBrowserBusy with how long until they may be free: while
// another session holds one, or the last one's pace there is lost and the
// longest spacing since hasn't passed. A grant lists at most maxSites sites,
// so a session holds at most that many, one by one in order, each released
// if a later one is refused.
func (s *Server) takeSiteLeases(ctx context.Context, reach paceReach, until time.Time) (*siteLeases, time.Duration, error) {
	sl := &siteLeases{Reach: reach, Pace: browser.Pace{}}
	for _, site := range reach.sites() {
		h, left, err := s.takeSiteLease(ctx, site, until)
		if err != nil {
			s.dropSiteLeases(context.WithoutCancel(ctx), sl)
			return nil, left, err
		}
		sl.Holds = append(sl.Holds, *h)
		for host, ms := range h.Pace {
			sl.Pace[host] = ms
		}
	}
	return sl, 0, nil
}

// takeSiteLease holds one site until until, as takeSiteLeases.
func (s *Server) takeSiteLease(ctx context.Context, site string, until time.Time) (*siteHold, time.Duration, error) {
	now := s.now()
	pk := pkBrowserSite(site)
	it, found, err := s.KV.Get(ctx, pk, skBrowserSiteLease)
	if err != nil {
		return nil, 0, err
	}
	if found && it.Lease > now.UnixMilli() {
		return nil, max(time.UnixMilli(it.Lease).Sub(now), time.Second), errBrowserBusy
	}
	var rec browserPaceRecord
	if found && json.Unmarshal(it.Doc, &rec) != nil {
		// A record planque can't read is a pace it doesn't have.
		rec = browserPaceRecord{Taken: true}
	}
	lost := rec.Lost
	if rec.Taken {
		// The last session's lease lapsed with its pace never handed back.
		lost = max(lost, it.Lease)
	}
	if free := time.UnixMilli(lost).Add(browserPaceSpare); lost > 0 && now.Before(free) {
		return nil, max(free.Sub(now), time.Second), errBrowserBusy
	}
	// A pace is the worker's wall-clock times, never planque's clock; and only
	// the site's own hosts are its.
	pace := onSite(livePace(rec.Pace, time.Now()), site)
	doc, err := json.Marshal(browserPaceRecord{Pace: pace, Taken: true})
	if err != nil {
		return nil, 0, err
	}
	next := store.Item{PK: pk, SK: skBrowserSiteLease, Doc: doc, Ver: it.Ver + 1, Lease: until.UnixMilli(), TTL: until.Add(time.Hour).Unix()}
	cond := store.Cond{NotExists: true}
	if found {
		cond = store.Cond{Ver: &it.Ver, LeaseFreeAt: now.UnixMilli()}
	}
	if err := s.KV.Put(ctx, next, cond); errors.Is(err, store.ErrCondition) {
		return nil, browserLeasePoll, errBrowserBusy
	} else if err != nil {
		return nil, 0, err
	}
	return &siteHold{Site: site, Ver: next.Ver, Pace: pace}, 0, nil
}

// onSite is p's hosts that are site's.
func onSite(p browser.Pace, site string) browser.Pace {
	out := browser.Pace{}
	for host, ms := range p {
		if paceSite(host) == site {
			out[host] = ms
		}
	}
	return out
}

// livePace is p without the hosts whose last page is past any spacing,
// and without a pace too big to be one.
func livePace(p browser.Pace, now time.Time) browser.Pace {
	if len(p) > browser.PaceHosts {
		return nil
	}
	out := browser.Pace{}
	for host, ms := range p {
		if host != "" && len(host) <= browser.PaceHostMax && now.Sub(time.UnixMilli(ms)) <= 2*browserPaceSpare {
			out[host] = ms
		}
	}
	return out
}

// startPace is the pace a session under l starts with, for the hosts it
// may reach (reach) and no others, and marks l started: nil without the
// warm browser, with a worker too old to take one, or with none of its
// hosts paced.
func (s *Server) startPace(ctx context.Context, l *browserLease, reach paceReach) browser.Pace {
	if l == nil || l.Sites == nil {
		return nil
	}
	l.Sites.Started = true
	l.Sites.Reach = reach
	own := reach.within(l.Sites.Pace)
	if _, n := s.workerState(ctx); n < browser.PaceContract || len(own) == 0 {
		return nil
	}
	return own
}

// startHosted starts a hosted session under l, with the pace the last
// session handed on when the warm browser is on.
func (s *Server) startHosted(ctx context.Context, w browser.Worker, l *browserLease, start browser.Start) (browser.Session, error) {
	start.Pace = s.startPace(ctx, l, paceReach{Sites: start.Sites, PageHosts: start.PageHosts})
	return w.Start(ctx, start)
}

// closeHosted closes a hosted session under l: with the warm browser on,
// its pace is checked against what planque sent it (its handle's Sent,
// plus also: hosts other requests sent it to) and kept for the next
// session, and the warm browser's lease freed.
func (s *Server) closeHosted(ctx context.Context, sess browser.Session, l *browserLease, also browser.Pace) ([]byte, error) {
	paced, ok := sess.(browser.Paced)
	if l == nil || l.Sites == nil || !ok {
		return sess.Close(ctx)
	}
	state, pace, err := paced.ClosePace(ctx)
	if err != nil {
		return state, err
	}
	sent := browser.Pace{}
	for host, ms := range paced.Sent() {
		sent[host] = ms
	}
	for host, ms := range also {
		sent[host] = max(sent[host], ms)
	}
	s.keepPace(context.WithoutCancel(ctx), l.Sites, pace, sent)
	return state, nil
}

// keepPace hands a closed session's pace on: the worker's, checked against
// sent, over the pace the session started with, each site's on its own
// record. It frees each site's lease, unless the lease lapsed and another
// session took it.
func (s *Server) keepPace(ctx context.Context, sl *siteLeases, pace browser.Pace, sent browser.Pace) {
	now := time.Now()
	next, lost := checkedPace(sl.Pace, pace, sent, sl.Reach, now)
	if len(lost) > 0 {
		s.log().WarnContext(ctx, "the browser's pace left out or moved back hosts planque sent it to: each waits the longest spacing", slog.Any("hosts", lost))
	}
	next = livePace(next, now)
	for i := range sl.Holds {
		h := &sl.Holds[i]
		if h.Kept {
			continue
		}
		doc, err := json.Marshal(browserPaceRecord{Pace: onSite(next, h.Site)})
		if err != nil {
			continue
		}
		ver := h.Ver
		if s.KV.Put(ctx, store.Item{PK: pkBrowserSite(h.Site), SK: skBrowserSiteLease, Doc: doc, Ver: h.Ver + 1, TTL: s.now().Add(time.Hour).Unix()}, store.Cond{Ver: &ver}) == nil {
			h.Kept = true
			h.Ver++
		}
	}
}

// checkedPace is the pace a session hands on: for each host, the latest of
// what it started with and what the worker gave back, where the worker's
// is a real one (at most browser.PaceHosts hosts, each named at most
// browser.PaceHostMax long, none past the longest spacing from now). A
// host planque sent the session to that the worker's pace leaves out, or
// names at a time before planque's call that first loaded a page there
// (browser.Paced.Sent), is lost: its last
// page is taken as now plus the longest spacing. It answers those hosts.
// Of the worker's pace, only the hosts the session may reach (reach) or was
// sent to are kept: any other is a host it was never on.
func checkedPace(started, worker, sent browser.Pace, reach paceReach, now time.Time) (browser.Pace, []string) {
	out := browser.Pace{}
	for host, ms := range started {
		out[host] = ms
	}
	ahead := now.Add(2 * browserPaceSpare).UnixMilli()
	if len(worker) > browser.PaceHosts {
		worker = nil
	}
	for host, ms := range worker {
		if _, ok := sent[host]; host == "" || len(host) > browser.PaceHostMax || !ok && !reach.has(host) {
			continue
		}
		out[host] = max(out[host], min(ms, ahead))
	}
	var lost []string
	late := now.Add(browserPaceSpare).UnixMilli()
	for host, ms := range sent {
		if got, ok := worker[host]; !ok || got < ms {
			lost = append(lost, host)
			out[host] = max(out[host], late)
		}
	}
	return out, lost
}

// dropSiteLeases frees the sites' leases after a session that didn't hand
// its pace back: one that never started keeps each site's pace before it;
// one that started counts it as lost.
func (s *Server) dropSiteLeases(ctx context.Context, sl *siteLeases) {
	if sl == nil {
		return
	}
	now := s.now()
	for i := range sl.Holds {
		h := &sl.Holds[i]
		if h.Kept {
			continue
		}
		rec := browserPaceRecord{Pace: h.Pace}
		if sl.Started {
			rec.Lost = now.UnixMilli()
		}
		doc, err := json.Marshal(rec)
		if err != nil {
			continue
		}
		ver := h.Ver
		if s.KV.Put(ctx, store.Item{PK: pkBrowserSite(h.Site), SK: skBrowserSiteLease, Doc: doc, Ver: h.Ver + 1, TTL: now.Add(time.Hour).Unix()}, store.Cond{Ver: &ver}) == nil {
			h.Kept = true
			h.Ver++
		}
	}
}
