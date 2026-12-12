package planque

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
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
//   - One hosted session runs at a time, across every account: a lease of
//     its own (BROWSERS / LEASE#0), taken beside the account's (and, like
//     it, lapsing by itself if never freed).
//   - Each session starts with the pace the session before it closed with,
//     whichever task served it, and closes with its own: planque keeps it on
//     that lease's record. Only a session's close answer, from planque's own
//     call to the worker, writes it.
//   - planque checks that pace against its own record of the hosts it sent
//     the session to (browser.Paced.Sent): a host the pace leaves out, or
//     names at a time before planque's call that first loaded a page
//     there, counts as
//     lost, and the next session waits the longest spacing there.
//   - A session that never handed its pace back (a task that ended, a close
//     that failed, a planque that stopped) leaves the lease's record taken:
//     the next session waits until that lease's end plus the longest
//     spacing, as a fresh task does today.
//   - The record is every account's, and stays in planque. A session is
//     handed only the hosts it may reach itself (its own sites and their
//     subdomains, and its page hosts), and planque keeps from its close only
//     those hosts and the ones it sent it to: a task never learns which
//     sites another account's sessions went to, and can't fill the record
//     with hosts of its own choosing. The spacing itself stays one for
//     every account, as a site's crawl-delay is asked of the agent.

// The global lease's key.
const (
	pkBrowsers       = "BROWSERS"
	skBrowsersLease  = "LEASE#0"
	browserPaceSpare = browserworker.MaxCrawlDelay
)

// browserPaceRecord is the global lease's record.
type browserPaceRecord struct {
	// Pace is each host's last page, as the last session to close handed it
	// on, with planque's lost hosts moved later.
	Pace browser.Pace `json:"pace,omitempty"`
	// Taken: a session holds the lease and hasn't handed its pace back. On
	// a lease that lapsed, its pace is lost.
	Taken bool `json:"taken,omitempty"`
	// Lost is when the last session ended without handing its pace back
	// (Unix ms): the next one waits browserPaceSpare past it.
	Lost int64 `json:"lost,omitempty"`
}

// globalLease is one hosted session's hold on the warm browser: kept with
// the account's lease (browserLease.Global), in the sign-in view's record
// too.
type globalLease struct {
	Ver int64 `json:"ver"`
	// Pace is what the session starts with.
	Pace browser.Pace `json:"pace,omitempty"`
	// Started: the session was asked to start, so a browser may have run.
	Started bool `json:"started,omitempty"`
	// Kept: the session's pace was handed back and the lease freed.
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

// takeGlobalLease holds the warm browser until until, or answers
// errBrowserBusy with how long until it may be free: while another
// session holds it, or the last one's pace is lost and the longest
// spacing since hasn't passed.
func (s *Server) takeGlobalLease(ctx context.Context, until time.Time) (*globalLease, time.Duration, error) {
	now := s.now()
	it, found, err := s.KV.Get(ctx, pkBrowsers, skBrowsersLease)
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
	// A pace is the worker's wall-clock times, never planque's clock.
	pace := livePace(rec.Pace, time.Now())
	doc, err := json.Marshal(browserPaceRecord{Pace: pace, Taken: true})
	if err != nil {
		return nil, 0, err
	}
	next := store.Item{PK: pkBrowsers, SK: skBrowsersLease, Doc: doc, Ver: it.Ver + 1, Lease: until.UnixMilli(), TTL: until.Add(time.Hour).Unix()}
	cond := store.Cond{NotExists: true}
	if found {
		cond = store.Cond{Ver: &it.Ver, LeaseFreeAt: now.UnixMilli()}
	}
	if err := s.KV.Put(ctx, next, cond); errors.Is(err, store.ErrCondition) {
		return nil, browserLeasePoll, errBrowserBusy
	} else if err != nil {
		return nil, 0, err
	}
	return &globalLease{Ver: next.Ver, Pace: pace}, 0, nil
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
	if l == nil || l.Global == nil {
		return nil
	}
	l.Global.Started = true
	l.Global.Reach = reach
	own := reach.within(l.Global.Pace)
	if _, n := s.workerState(ctx); n < browser.PaceContract || len(own) == 0 {
		return nil
	}
	return own
}

// startHosted starts a hosted session under l, with the pace the last
// session handed on when the warm browser is on.
func (s *Server) startHosted(ctx context.Context, w browser.Worker, l *browserLease, start browser.Start) (browser.Session, error) {
	start.Pace = s.startPace(ctx, l, paceReach{Sites: start.Sites, PageHosts: start.PageHosts})
	return s.startWhenReady(ctx, w, start)
}

// closeHosted closes a hosted session under l: with the warm browser on,
// its pace is checked against what planque sent it (its handle's Sent,
// plus also: hosts other requests sent it to) and kept for the next
// session, and the warm browser's lease freed.
func (s *Server) closeHosted(ctx context.Context, sess browser.Session, l *browserLease, also browser.Pace) ([]byte, error) {
	// The worker's task ends with its one session: the next start meets its
	// fresh one (browser_settle.go).
	defer s.noteHostedEnd(context.WithoutCancel(ctx))
	paced, ok := sess.(browser.Paced)
	if l == nil || l.Global == nil || !ok {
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
	s.keepPace(context.WithoutCancel(ctx), l.Global, pace, sent)
	return state, nil
}

// keepPace hands a closed session's pace on: the worker's, checked against
// sent, over the pace the session started with. It frees the warm
// browser's lease, unless the lease lapsed and another session took it.
func (s *Server) keepPace(ctx context.Context, gl *globalLease, pace browser.Pace, sent browser.Pace) {
	now := time.Now()
	next, lost := checkedPace(gl.Pace, pace, sent, gl.Reach, now)
	if len(lost) > 0 {
		s.log().WarnContext(ctx, "the browser's pace left out or moved back hosts planque sent it to: each waits the longest spacing", slog.Any("hosts", lost))
	}
	doc, err := json.Marshal(browserPaceRecord{Pace: livePace(next, now)})
	if err != nil {
		return
	}
	ver := gl.Ver
	if s.KV.Put(ctx, store.Item{PK: pkBrowsers, SK: skBrowsersLease, Doc: doc, Ver: gl.Ver + 1, TTL: s.now().Add(time.Hour).Unix()}, store.Cond{Ver: &ver}) == nil {
		gl.Kept = true
		gl.Ver++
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

// dropGlobalLease frees the warm browser's lease after a session that
// didn't hand its pace back: one that never started keeps the pace before
// it; one that started counts as lost.
func (s *Server) dropGlobalLease(ctx context.Context, gl *globalLease) {
	if gl == nil || gl.Kept {
		return
	}
	now := s.now()
	rec := browserPaceRecord{Pace: gl.Pace}
	if gl.Started {
		rec.Lost = now.UnixMilli()
	}
	doc, err := json.Marshal(rec)
	if err != nil {
		return
	}
	ver := gl.Ver
	_ = s.KV.Put(ctx, store.Item{PK: pkBrowsers, SK: skBrowsersLease, Doc: doc, Ver: gl.Ver + 1, TTL: now.Add(time.Hour).Unix()}, store.Cond{Ver: &ver})
}
