package planque

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
// memory. A second task, kept warm, could take the next session long after
// its own start, maybe on the same site, before that site's spacing has
// passed. So with the warm browser on, the spacing lives in planque's store
// (docs/browser-scale-out.md, section 1):
//
//   - Each site a session lists is leased while the session is at work: one
//     lease per registrable domain (BROWSERSITE#<domain> / LEASE), taken
//     beside the account's own lease, in sorted order, and given back while
//     the session only waits (browser_rest.go). They're freed at once
//     when one of the set is held. Two sessions on the same site, or on
//     sites that nest, run one after the other; on different sites, at once.
//   - Every host's spacing is one slot (BROWSERPACE#<domain> / <host>): the
//     time of its last page and the spacing after it, in seconds, and nothing
//     else. A session starts, and wakes, with the slots of the hosts it may
//     reach, and its rest and its close write back each host's last page,
//     checked against
//     planque's record of the hosts it sent the session to
//     (browser.Paced.Sent): a host the pace leaves out, or names at a time
//     before planque's call that first loaded a page there, counts as lost,
//     and the next session waits the longest spacing there. A worker's time
//     is never kept past planque's own now, so no close can push a host's
//     next page into the future for other accounts.
//   - No other session loads a page on a leased site's host while the lease
//     is held: the worker's browser reaches only its session's sites (its
//     proxy), and a page host gets only the worker's own fetch of an asset,
//     never a page, which the spacing doesn't count (browserworker's
//     assets.go), and a session at rest reaches nothing. So the slots need
//     no write while a session is at work.
//   - A session that never handed its pace back (a task that ended, a close
//     that failed, a planque that stopped) leaves its sites' leases taken:
//     each of those sites waits until its lease's end plus the longest
//     spacing, as a fresh task does today.
//   - The records are every account's, and stay in planque. A session is
//     handed only the hosts it may reach itself (its own sites and their
//     subdomains, and its page hosts), and planque keeps from its close only
//     those hosts and the ones it sent it to: a task never learns which
//     sites another account's sessions went to, and can't fill the records
//     with hosts of its own choosing. A lease names a random holder, never
//     an account, and a slot carries no address: only its host.

// The records' keys.
const (
	pkBrowsers       = "BROWSERS"
	pkSitePrefix     = "BROWSERSITE#"
	skSiteLease      = "LEASE"
	pkPacePrefix     = "BROWSERPACE#"
	browserPaceSpare = browserworker.MaxCrawlDelay
	// siteLeasesMost is the most sites one session leases: a browser
	// connection lists at most maxSites.
	siteLeasesMost = maxSites
)

// siteLeaseRecord is a site's lease record. Its end is the item's Lease.
type siteLeaseRecord struct {
	// Holder names the session's leases (a random id, never an account).
	Holder string `json:"holder,omitempty"`
	// Taken: a session holds the lease and hasn't handed its pace back. On
	// a lease that lapsed, its pace is lost.
	Taken bool `json:"taken,omitempty"`
	// Lost is when the last session ended without handing its pace back
	// (Unix ms): the next one waits browserPaceSpare past it.
	Lost int64 `json:"lost,omitempty"`
}

// paceSlot is a host's slot: its last page's time, and nothing else. It's
// shared across accounts, so it never carries an address, a path or
// anything a page said.
type paceSlot struct {
	// Last is the host's last page, Unix ms; a lost host's is set the
	// longest spacing ahead.
	Last int64 `json:"last"`
}

// siteHold is one site's lease, held at Ver.
type siteHold struct {
	Domain string `json:"domain"`
	Ver    int64  `json:"ver"`
}

// siteLeases is one hosted session's hold on its sites: kept with the
// account's lease (browserLease.Sites), in the sign-in view's record too.
type siteLeases struct {
	Holder string     `json:"holder"`
	Held   []siteHold `json:"held,omitempty"`
	// Pace is what the session starts with, read from its hosts' slots.
	Pace browser.Pace `json:"pace,omitempty"`
	// Started: the session was asked to start, so a browser may have run.
	Started bool `json:"started,omitempty"`
	// Kept: the session's pace was handed back and the leases freed.
	Kept bool `json:"kept,omitempty"`
	// Reach is what the session may reach, set when it starts: the only
	// hosts it's handed, and (with those planque sent it to) the only ones
	// kept from its close.
	Reach paceReach `json:"reach,omitempty"`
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
	host := strings.ToLower(paceHostOf(key))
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

// paceHostOf is a pace key's host, without its port.
func paceHostOf(key string) string {
	if host, _, err := net.SplitHostPort(key); err == nil {
		return host
	}
	return key
}

// leaseDomain is the key a site, or a host, is leased and paced under: its
// registrable domain, or the host itself when it has none (an address, a
// name under no suffix).
func leaseDomain(site string) string {
	host := strings.TrimSuffix(strings.ToLower(paceHostOf(strings.TrimSpace(site))), ".")
	if d, ok := browser.RegistrableDomain(host); ok {
		return d
	}
	return host
}

// leaseDomains is sites' lease keys, sorted, each once.
func leaseDomains(sites []string) []string {
	var out []string
	for _, site := range sites {
		if d := leaseDomain(site); d != "" {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func pkSite(domain string) string { return pkSitePrefix + domain }
func pkPace(key string) string    { return pkPacePrefix + leaseDomain(key) }

// takeSiteLeases holds every site in sites until until, one lease per
// registrable domain, taken in sorted order. When one is held, or still
// waits out a lost pace, the ones already taken are freed at once and it
// answers errBrowserBusy with how long until that one may be free.
func (s *Server) takeSiteLeases(ctx context.Context, sites []string, until time.Time) (*siteLeases, time.Duration, error) {
	domains := leaseDomains(sites)
	if len(domains) == 0 {
		// Every hosted session lists its sites (grantSitesRefusal): one with
		// none would run with no site held and no spacing kept.
		return nil, 0, errors.New("a hosted session lists at least one site")
	}
	if len(domains) > siteLeasesMost {
		return nil, 0, fmt.Errorf("a session leases at most %d sites, not %d", siteLeasesMost, len(domains))
	}
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, 0, err
	}
	sl := &siteLeases{Holder: hex.EncodeToString(id[:])}
	for _, d := range domains {
		ver, left, err := s.takeSiteLease(ctx, d, sl.Holder, until)
		if err != nil {
			// No session waits holding part of a set.
			s.freeSiteLeases(context.WithoutCancel(ctx), sl, false)
			return nil, left, err
		}
		sl.Held = append(sl.Held, siteHold{Domain: d, Ver: ver})
	}
	return sl, 0, nil
}

// takeSiteLease holds domain's lease until until, at the version it
// answers, or answers errBrowserBusy with how long until it may be free:
// while another session holds it, or the last one's pace is lost and the
// longest spacing since hasn't passed.
func (s *Server) takeSiteLease(ctx context.Context, domain, holder string, until time.Time) (int64, time.Duration, error) {
	now := s.now()
	it, found, err := s.KV.Get(ctx, pkSite(domain), skSiteLease)
	if err != nil {
		return 0, 0, err
	}
	if found && it.Lease > now.UnixMilli() {
		return 0, max(time.UnixMilli(it.Lease).Sub(now), time.Second), &busyError{busySite}
	}
	var rec siteLeaseRecord
	if found && json.Unmarshal(it.Doc, &rec) != nil {
		// A record planque can't read is a pace it doesn't have.
		rec = siteLeaseRecord{Taken: true}
	}
	lost := rec.Lost
	if rec.Taken {
		// The last session's lease lapsed with its pace never handed back.
		lost = max(lost, it.Lease)
	}
	if free := time.UnixMilli(lost).Add(browserPaceSpare); lost > 0 && now.Before(free) {
		return 0, max(free.Sub(now), time.Second), &busyError{busySpacing}
	}
	doc, err := json.Marshal(siteLeaseRecord{Holder: holder, Taken: true})
	if err != nil {
		return 0, 0, err
	}
	next := store.Item{PK: pkSite(domain), SK: skSiteLease, Doc: doc, Ver: it.Ver + 1, Lease: until.UnixMilli(), TTL: until.Add(time.Hour).Unix()}
	cond := store.Cond{NotExists: true}
	if found {
		cond = store.Cond{Ver: &it.Ver, LeaseFreeAt: now.UnixMilli()}
	}
	if err := s.KV.Put(ctx, next, cond); errors.Is(err, store.ErrCondition) {
		return 0, browserLeasePoll, &busyError{busySite}
	} else if err != nil {
		return 0, 0, err
	}
	return next.Ver, 0, nil
}

// freeSiteLeases frees each of sl's leases still held at its version; with
// lost, each site's next session waits the longest spacing.
func (s *Server) freeSiteLeases(ctx context.Context, sl *siteLeases, lost bool) {
	now := s.now()
	rec := siteLeaseRecord{}
	if lost {
		rec.Lost = now.UnixMilli()
	}
	doc, err := json.Marshal(rec)
	if err != nil {
		return
	}
	for i := range sl.Held {
		h := &sl.Held[i]
		ver := h.Ver
		if s.KV.Put(ctx, store.Item{PK: pkSite(h.Domain), SK: skSiteLease, Doc: doc, Ver: ver + 1, TTL: now.Add(time.Hour).Unix()}, store.Cond{Ver: &ver}) == nil {
			h.Ver++
		}
	}
}

// readPace is the slots of the hosts reach may reach: its sites' and its
// page hosts'.
func (s *Server) readPace(ctx context.Context, reach paceReach) browser.Pace {
	out := browser.Pace{}
	for _, d := range leaseDomains(append(slices.Clone(reach.Sites), reach.PageHosts...)) {
		items, err := s.KV.Query(ctx, pkPacePrefix+d, "")
		if err != nil {
			continue
		}
		for _, it := range items {
			var slot paceSlot
			if json.Unmarshal(it.Doc, &slot) == nil && reach.has(it.SK) {
				out[it.SK] = max(out[it.SK], slot.Last)
			}
		}
	}
	return out
}

// putSlot writes key's slot over it (as read, found or not), conditional on
// it being unchanged.
func (s *Server) putSlot(ctx context.Context, key string, slot paceSlot, it store.Item, found bool) error {
	doc, err := json.Marshal(slot)
	if err != nil {
		return err
	}
	ttl := time.UnixMilli(slot.Last).Add(2*browserPaceSpare + time.Hour).Unix()
	cond := store.Cond{NotExists: true}
	if found {
		ver := it.Ver
		cond = store.Cond{Ver: &ver}
	}
	return s.KV.Put(ctx, store.Item{PK: pkPace(key), SK: key, Doc: doc, Ver: it.Ver + 1, TTL: ttl}, cond)
}

// keepSlot moves key's slot's last page to at least ms, never earlier, and
// answers whether the slot holds it: false when the store failed, or
// another writer kept winning.
func (s *Server) keepSlot(ctx context.Context, key string, ms int64) bool {
	for range 3 {
		it, found, err := s.KV.Get(ctx, pkPace(key), key)
		if err != nil {
			return false
		}
		var slot paceSlot
		if found && json.Unmarshal(it.Doc, &slot) == nil && slot.Last >= ms {
			return true
		}
		slot.Last = ms
		switch err := s.putSlot(ctx, key, slot, it, found); {
		case err == nil:
			return true
		case !errors.Is(err, store.ErrCondition):
			return false
		}
	}
	return false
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
// may reach (reach) and no others, read from their slots, and marks l
// started: nil without the warm browser, with a worker too old to take
// one, or with none of its hosts paced.
func (s *Server) startPace(ctx context.Context, w browser.Worker, l *browserLease, reach paceReach) browser.Pace {
	if l == nil || l.Sites == nil {
		return nil
	}
	l.Sites.Started = true
	l.Sites.Reach = reach
	l.Sites.Pace = livePace(s.readPace(ctx, reach), time.Now())
	// The worker the session starts on says whether it takes a pace: the one for plain reads alone (PlainBrowser) can
	// be older or newer than the browser worker.
	if _, n := s.stateOf(ctx, w); n < browser.PaceContract || len(l.Sites.Pace) == 0 {
		return nil
	}
	return l.Sites.Pace
}

// startHosted starts a hosted session under l, with its hosts' pace when
// the warm browser is on.
func (s *Server) startHosted(ctx context.Context, w browser.Worker, l *browserLease, start browser.Start) (browser.Session, error) {
	start.Pace = s.startPace(ctx, w, l, paceReach{Sites: start.Sites, PageHosts: start.PageHosts})
	sess, err := s.startWhenReady(ctx, w, start)
	if err != nil && l != nil && (browser.NotReady(err) || errors.Is(err, browser.ErrWorkerBusy)) {
		// No task took it: back in the line, waiting for a task, with its
		// place (browser_line.go). Its lease is dropped by its caller.
		retry, reason := lineRetryLeast, lineReasonWaiting
		if se := (*browser.SettlingError)(nil); errors.As(err, &se) {
			retry, reason = max(retry, time.Duration(se.RetryAfter)*time.Second), browser.ReasonSettling
		}
		if lerr := s.lineNoTask(ctx, l, retry, reason); lerr != nil {
			return nil, lerr
		}
	}
	if err == nil && l != nil {
		// From here the session runs on its credits (browser_holds.go).
		l.Started = true
		// And its task is kept from scale-in (browser_pool.go).
		s.poolStarted(ctx, l, sess)
	}
	return sess, err
}

// closeHosted closes a hosted session under l: with the warm browser on,
// its pace is checked against what planque sent it (its handle's Sent,
// plus also: hosts other requests sent it to) and kept in its hosts'
// slots, and its sites' leases freed.
func (s *Server) closeHosted(ctx context.Context, sess browser.Session, l *browserLease, also browser.Pace) ([]byte, error) {
	// The worker's task ends with its one session, unless it says that it
	// goes on: the next start meets its fresh one (browser_settle.go).
	defer func() {
		if c, ok := sess.(browser.Continuing); !ok || !c.GoesOn() {
			s.noteHostedEnd(context.WithoutCancel(ctx))
		}
	}()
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
// sent, into its hosts' slots, and frees its sites' leases.
func (s *Server) keepPace(ctx context.Context, sl *siteLeases, pace browser.Pace, sent browser.Pace) {
	now := time.Now()
	next, lost := checkedPace(sl.Pace, pace, sent, sl.Reach, now)
	if len(lost) > 0 {
		s.log().WarnContext(ctx, "the browser's pace left out or moved back hosts planque sent it to: each waits the longest spacing", slog.Any("hosts", lost))
	}
	kept := true
	for host, ms := range livePace(next, now) {
		if ms > sl.Pace[host] && !s.keepSlot(ctx, host, ms) {
			kept = false
		}
	}
	if !kept {
		s.log().WarnContext(ctx, "a closed session's pace couldn't all be kept: its sites wait the longest spacing")
	}
	// A pace not kept is a pace lost: the sites wait, as for a session that
	// never handed back.
	s.freeSiteLeases(ctx, sl, !kept)
	sl.Kept = true
}

// checkedPace is the pace a session hands on: for each host, the latest of
// what it started with and what the worker gave back, where the worker's
// is a real one (at most browser.PaceHosts hosts, each named at most
// browser.PaceHostMax long), and never past now: a worker's time can't
// stall a host for other sessions. A host planque sent the session to that
// the worker's pace leaves out, or names at a time before planque's call
// that first loaded a page there (browser.Paced.Sent), is lost: its last
// page is taken as now plus the longest spacing. It answers those hosts.
// Of the worker's pace, only the hosts the session may reach (reach) or was
// sent to are kept: any other is a host it was never on.
func checkedPace(started, worker, sent browser.Pace, reach paceReach, now time.Time) (browser.Pace, []string) {
	out := browser.Pace{}
	for host, ms := range started {
		out[host] = ms
	}
	if len(worker) > browser.PaceHosts {
		worker = nil
	}
	for host, ms := range worker {
		if _, ok := sent[host]; host == "" || len(host) > browser.PaceHostMax || !ok && !reach.has(host) {
			continue
		}
		out[host] = max(out[host], min(ms, now.UnixMilli()))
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

// dropSiteLeases frees a session's sites after it didn't hand its pace
// back: one that never started frees them as they were; one that started
// counts as lost, its sites waiting the longest spacing.
func (s *Server) dropSiteLeases(ctx context.Context, sl *siteLeases) {
	if sl == nil || sl.Kept {
		return
	}
	s.freeSiteLeases(ctx, sl, sl.Started)
	sl.Kept = true
}
