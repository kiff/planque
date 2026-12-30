package planque

import (
	"context"
	"crypto/rand"
	"errors"
	"strconv"
	"time"

	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// An account's hosted browser runs Server.BrowserSessions sessions at a
// time (one unless set, at most maxBrowserSessions): a taf's call, a pay, or
// the owner's live sign-in view, and one plain read beside them, which runs no browser (skPlainLease). With browser holds on (Server.BrowserHolds)
// and a pool setter (Server.BrowserSetter) there's no per-account cap: each session holds its own credits at KIFF
// first, so an account runs as many at once as its credits pay for, and the
// pool grows with them (browser_pool.go; docs/browser-scale-out.md §8). Two sessions of one grant at once are
// safe: each seals its sign-ins only over the version it opened with
// (keepBrowserState), so an older copy never overwrites a refreshed one. The worker's own cap is shared by every account, so without
// this one account's calls could hold every session. Each session takes a
// lease, a record under the account's own key that only planque writes,
// from the grant's tenant and never from a call's input; it lapses by itself
// (browserLeaseSpare past the call's deadline) if the call never frees it.
//
// A call that finds the account's browser busy is refused before anything
// is sent (browser_busy), with the seconds to wait. A call the owner
// approved waits for it instead, up to browserLeaseWait and never past its
// permit: asking the owner twice for one call is worse than a short wait.
// The wait is short enough that it and the call fit inside KIFF's forward
// timeout (kiffForwardTimeout): past that, KIFF records a call as maybe
// sent and never sends it again, which is worse than either.

// maxBrowserSessions is the most sessions one account's hosted browser may
// run at once, whatever is set: the worker's own cap is shared by every
// account.
const maxBrowserSessions = 3

// browserSessions is how many sessions one account's hosted browser runs
// at once: BrowserSessions, 1 when unset, at most maxBrowserSessions; 0,
// for no per-account cap, with browser holds on and a pool setter: credits
// bound each account, and the pool grows with them. Holds with no setter
// keep the cap, since a fixed pool can't grow and one account could take
// every task.
func (s *Server) browserSessions() int {
	if s.BrowserHolds && s.BrowserSetter != nil {
		return 0
	}
	return min(max(s.BrowserSessions, 1), maxBrowserSessions)
}

// skBrowserRun is the lease of one session with no per-account cap: its own
// record, so sessions never contend for a slot.
func skBrowserRun() string { return "BROWSERLEASE#R" + rand.Text() }

// kiffForwardTimeout is how long KIFF's gateway waits for a tool's answer
// (kiff/cloud's ForwardTimeout); browserCallRoom, what an approved call
// keeps of it for its own run after waiting for the account's browser.
const (
	kiffForwardTimeout = 30 * time.Second
	browserCallRoom    = 10 * time.Second
)

// browserRunNeeds is what an approved call keeps of its request's own
// deadline for the run, when the request has one: the wait ends that much
// before it.
var browserRunNeeds = 15 * time.Second

var (
	// browserLeaseWait is the longest an approved call waits for the
	// account's browser, leaving browserCallRoom of kiffForwardTimeout for
	// the call itself; browserLeasePoll, how often it looks again.
	browserLeaseWait = 20 * time.Second
	browserLeasePoll = time.Second
	// browserLeaseSpare is how long past its call's deadline a lease
	// outlives a call that never freed it; browserLeaseLongest, the lease
	// of a call with no deadline.
	browserLeaseSpare   = 30 * time.Second
	browserLeaseLongest = 5 * time.Minute
)

// errBrowserBusy: a session has to wait before it starts, with nothing sent.
var errBrowserBusy = errors.New("the browser is busy with another call")

// Why a call was answered browser_busy, for planque's own log: the call's
// line says it beside the code (noteCall). The answer never does: a site
// that another account's session is on reads as any other wait does
// (docs/browser-scale-out.md, section 3).
const (
	busySite     = "site_in_use"      // another session is on one of its sites
	busySpacing  = "site_spacing"     // the site's last session left no pace: the longest spacing is kept
	busyAccount  = "account_sessions" // the account runs as many sessions as it may
	busyTurn     = "turn"             // others in the line come first
	busyTask     = "no_task"          // no worker task was free
	busySettling = "settling"         // a fresh task is getting ready
	busyPages    = "page_spacing"     // the site's own pause between two pages
)

// busyError is errBrowserBusy with why.
type busyError struct{ why string }

func (e *busyError) Error() string { return errBrowserBusy.Error() }

func (e *busyError) Is(target error) bool { return target == errBrowserBusy }

// busyWhy is why err is a wait, or "".
func busyWhy(err error) string {
	if w := (*lineWait)(nil); errors.As(err, &w) {
		return w.Why
	}
	if b := (*busyError)(nil); errors.As(err, &b) {
		return b.why
	}
	return ""
}

// browserLease is one session's hold on the account's browser.
type browserLease struct {
	PK, SK string
	Ver    int64
	// Sites is the session's sites' leases, held with the account's while
	// the warm browser is on (browser_pace.go).
	Sites *siteLeases `json:",omitempty"`
	// Rests is what the session may reach, while it rests with its sites
	// given back (browser_rest.go): it holds none of them.
	Rests *paceReach `json:",omitempty"`
	// Holds are the session's credits held at KIFF (browser_holds.go): the
	// lease's own, then a hand-over's from where it ends. Each settles once,
	// when the lease is dropped.
	Holds []leaseHold `json:",omitempty"`
	// Tenant is the account whose credits Holds are.
	Tenant string `json:",omitempty"`
	// Started: the worker started the session, so its holds settle at the
	// seconds it ran; one that never started settles at nothing.
	Started bool `json:",omitempty"`
	// Run is the session's record in the pool, until RunUntil (unix ms),
	// with a pool setter (browser_pool.go).
	Run      string `json:",omitempty"`
	RunUntil int64  `json:",omitempty"`
	// AgentRun is the kiff/agents run the session's call was made in, from
	// its permit: each of its holds names it, so KIFF rounds the run's
	// browser seconds once (browser_holds.go).
	AgentRun string `json:",omitempty"`
	// LineGrant is the grant the session's place in the line was kept for,
	// with the sites it leased and its lease's end: a start no task took puts
	// it back in the line (browser_line.go), with the place it had: when it
	// joined and the bound its credits were checked for.
	LineGrant  string   `json:",omitempty"`
	LineSites  []string `json:",omitempty"`
	LineUntil  int64    `json:",omitempty"`
	LineJoined int64    `json:",omitempty"`
	LineBound  int64    `json:",omitempty"`
}

func skBrowserLease(n int) string { return "BROWSERLEASE#" + strconv.Itoa(n) }

// skPlainLease is the lease of an account's one plain read at a time. It
// runs no browser, so it takes none of the account's: counted as one, a
// product's look ended the browser its own run was in, and the run's next
// page waited for a fresh one.
const skPlainLease = "BROWSERLEASE#PLAIN"

type plainReadKey struct{}

// withPlainRead marks a lease as a plain read's (skPlainLease).
func withPlainRead(ctx context.Context) context.Context {
	return context.WithValue(ctx, plainReadKey{}, true)
}

type ownWorkerKey struct{}

// withOwnWorker marks a plain read's lease as one served by the worker for
// plain reads alone (Server.PlainBrowser): it waits in no browser's line and
// counts as no browser in the pool, since it takes none of their tasks.
func withOwnWorker(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownWorkerKey{}, true)
}

func onOwnWorker(ctx context.Context) bool { return ctx.Value(ownWorkerKey{}) != nil }

// slotKeys are the leases a session of the account may take, any free one.
func (s *Server) slotKeys(ctx context.Context) []string {
	if ctx.Value(plainReadKey{}) != nil {
		return []string{skPlainLease}
	}
	keys := make([]string, s.browserSessions())
	for n := range keys {
		keys[n] = skBrowserLease(n)
	}
	return keys
}

// takeBrowserLease holds one of tenant's sessions until until, as
// takeBrowserSlot does, and, with browser holds on, the session's credits
// at KIFF before anything starts: a hold KIFF refuses or doesn't answer
// frees the slot at once and answers a *creditsRefusal.
func (s *Server) takeBrowserLease(ctx context.Context, tenant string, sites []string, until time.Time) (*browserLease, time.Duration, error) {
	if s.BrowserHolds && !onOwnWorker(ctx) {
		if grant := lineGrantOf(ctx); grant != "" {
			// A taf's call takes its turn in the line (browser_line.go).
			l, left, err := s.takeInLine(ctx, tenant, grant, sites, until)
			if l != nil {
				l.Tenant = tenant
			}
			return l, left, err
		}
	}
	l, left, err := s.takeBrowserSlot(ctx, tenant, sites, until)
	if err != nil || !s.BrowserHolds {
		if err == nil && !onOwnWorker(ctx) {
			s.poolRun(ctx, l, until)
		}
		return l, left, err
	}
	if err := s.holdCredits(ctx, l, tenant, s.now(), until, ""); err != nil {
		s.dropBrowserLease(context.WithoutCancel(ctx), l)
		return nil, 0, err
	}
	// Only a session with its credits held is in the pool: one KIFF refused
	// never raises the task count. A read on its own worker is in none.
	if !onOwnWorker(ctx) {
		s.poolRun(ctx, l, until)
	}
	return l, 0, nil
}

// takeBrowserSlot holds one of tenant's sessions until until, with the
// leases of the sites it lists (sites) while the warm browser is on, or
// answers errBrowserBusy with how long until the first one frees. An
// account at its cap ends one of its own that only waits first (endIdleRun):
// a kept browser keeps no call out. A plain read that waits for the
// account's other one ends none, since no browser is in its way. It holds
// no credits (takeBrowserLease does).
func (s *Server) takeBrowserSlot(ctx context.Context, tenant string, sites []string, until time.Time) (*browserLease, time.Duration, error) {
	l, left, err := s.takeFreeSlot(ctx, tenant, sites, until)
	if busyWhy(err) == busyAccount && ctx.Value(plainReadKey{}) == nil && s.endIdleRun(ctx, tenant) {
		return s.takeFreeSlot(ctx, tenant, sites, until)
	}
	return l, left, err
}

func (s *Server) takeFreeSlot(ctx context.Context, tenant string, sites []string, until time.Time) (*browserLease, time.Duration, error) {
	now := s.now()
	pk := tenantPK(tenant)
	if s.browserSessions() == 0 {
		sk := skBrowserRun()
		next := store.Item{PK: pk, SK: sk, Doc: []byte("{}"), Ver: 1, Lease: until.UnixMilli(), TTL: until.Add(time.Hour).Unix()}
		if err := s.KV.Put(ctx, next, store.Cond{NotExists: true}); err != nil {
			return nil, 0, err
		}
		return s.leased(ctx, &browserLease{PK: pk, SK: sk, Ver: next.Ver}, sites, until)
	}
	soonest := time.Duration(-1)
	for _, sk := range s.slotKeys(ctx) {
		it, found, err := s.KV.Get(ctx, pk, sk)
		if err != nil {
			return nil, 0, err
		}
		if found && it.Lease > now.UnixMilli() {
			if left := time.UnixMilli(it.Lease).Sub(now); soonest < 0 || left < soonest {
				soonest = left
			}
			continue
		}
		next := store.Item{PK: pk, SK: sk, Doc: []byte("{}"), Ver: it.Ver + 1, Lease: until.UnixMilli(), TTL: until.Add(time.Hour).Unix()}
		cond := store.Cond{NotExists: true}
		if found {
			cond = store.Cond{Ver: &it.Ver, LeaseFreeAt: now.UnixMilli()}
		}
		if err := s.KV.Put(ctx, next, cond); errors.Is(err, store.ErrCondition) {
			// Another call took it between the read and the write.
			if soonest < 0 {
				soonest = browserLeasePoll
			}
			continue
		} else if err != nil {
			return nil, 0, err
		}
		return s.leased(ctx, &browserLease{PK: pk, SK: sk, Ver: next.Ver}, sites, until)
	}
	return nil, max(soonest, time.Second), &busyError{busyAccount}
}

// leased completes a session's lease l, just taken: its sites' leases while
// the warm browser is on, then its record in the pool.
func (s *Server) leased(ctx context.Context, l *browserLease, sites []string, until time.Time) (*browserLease, time.Duration, error) {
	if s.BrowserWarm {
		// One hosted session at a time on a site, across accounts, as
		// the warm browser keeps a site's spacing (browser_pace.go).
		sl, left, err := s.takeSiteLeases(ctx, sites, until)
		if err != nil {
			s.dropBrowserLease(context.WithoutCancel(ctx), l)
			return nil, left, err
		}
		l.Sites = sl
	}
	return l, 0, nil
}

// dropBrowserLease frees l, unless it lapsed and another session took it.
func (s *Server) dropBrowserLease(ctx context.Context, l *browserLease) {
	if l == nil {
		return
	}
	s.settleHolds(ctx, l)
	s.dropSiteLeases(ctx, l.Sites)
	s.poolDone(ctx, l)
	ver := l.Ver
	_ = s.KV.Put(ctx, store.Item{PK: l.PK, SK: l.SK, Doc: []byte("{}"), Ver: l.Ver + 1, TTL: s.now().Add(time.Hour).Unix()}, store.Cond{Ver: &ver})
}

// callLeaseUntil is how long a call's session holds the account's browser:
// past the call's own deadline by browserLeaseSpare, or browserLeaseLongest
// when it has none.
func (s *Server) callLeaseUntil(ctx context.Context) time.Time {
	if d, ok := ctx.Deadline(); ok {
		return d.Add(browserLeaseSpare)
	}
	return s.now().Add(browserLeaseLongest)
}

// leaseForCall takes the account's browser for a call: at once, or, for a
// call the owner approved (its permit names the approval), waiting up to
// browserLeaseWait and never past the permit. It answers the wait left when
// the browser stays busy.
func (s *Server) leaseForCall(ctx context.Context, tenant string, sites []string, p permit.Permit) (*browserLease, time.Duration, error) {
	ctx = withHoldRun(ctx, p.Run)
	var l *browserLease
	left, err := s.untilFree(ctx, s.waitEnd(ctx, p), func() (left time.Duration, err error) {
		l, left, err = s.takeBrowserLease(ctx, tenant, sites, s.callLeaseUntil(ctx))
		return left, err
	})
	return l, left, err
}

// waitEnd is until when a call under p waits for a browser, or a site, that
// is busy: now, but for one the owner approved.
func (s *Server) waitEnd(ctx context.Context, p permit.Permit) time.Time {
	if p.Approval == "" {
		return s.now()
	}
	return s.waitEndAt(ctx, p.Expires)
}

// waitEndAt is until when something its person said yes to waits: up to
// browserLeaseWait, and never past exp, when that yes ends.
func (s *Server) waitEndAt(ctx context.Context, exp time.Time) time.Time {
	end := s.now().Add(browserLeaseWait)
	if !exp.IsZero() && exp.Before(end) {
		end = exp
	}
	// And never so late that the run itself can't finish before the request's
	// own deadline, whatever its caller's timeout is.
	if d, ok := ctx.Deadline(); ok && d.Add(-browserRunNeeds).Before(end) {
		end = d.Add(-browserRunNeeds)
	}
	return end
}
