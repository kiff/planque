package planque

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/store"
)

// A browser grant's calls in the owner's own Chrome run one at a time: a
// call holds the grant's lease from before it reads the connection's latest
// page until its answer, so the next call sees that page, and the owner's
// Chrome is never sent a second step of the connection while one runs (the
// extension's queue then answered seven opens at once with silence, and the
// late ones still loaded). One more call may wait for the lease, up to
// chromeQueueWait; any call beyond that is refused at once (browser_busy),
// so a burst is answered, never queued. The hosted browser has its own
// lease, per account (browser_lease.go).

// chromeQueueWait is the longest a call waits for the one in flight: what's
// left of planque's 30 s after the step's own wait (chromeWait) and some
// room.
var chromeQueueWait = 8 * time.Second

// chromeCallLeaseFor is how long a call's lease holds when it's never
// freed: past the longest a call runs.
var chromeCallLeaseFor = chromeCallBudget + chromeQueueWait + 5*time.Second

func skChromeCall(grant string) string { return "CHROMECALL#" + grant }
func skChromeWait(grant string) string { return "CHROMEWAIT#" + grant }

// takeOneLease holds the lease at pk/sk until until, or answers
// errBrowserBusy with how long until it frees.
func (s *Server) takeOneLease(ctx context.Context, pk, sk string, until time.Time) (*browserLease, time.Duration, error) {
	now := s.now()
	it, found, err := s.KV.Get(ctx, pk, sk)
	if err != nil {
		return nil, 0, err
	}
	if found && it.Lease > now.UnixMilli() {
		return nil, max(time.UnixMilli(it.Lease).Sub(now), time.Second), errBrowserBusy
	}
	next := store.Item{PK: pk, SK: sk, Doc: []byte("{}"), Ver: it.Ver + 1, Lease: until.UnixMilli(), TTL: until.Add(time.Hour).Unix()}
	cond := store.Cond{NotExists: true}
	if found {
		cond = store.Cond{Ver: &it.Ver, LeaseFreeAt: now.UnixMilli()}
	}
	if err := s.KV.Put(ctx, next, cond); errors.Is(err, store.ErrCondition) {
		return nil, time.Second, errBrowserBusy
	} else if err != nil {
		return nil, 0, err
	}
	return &browserLease{PK: pk, SK: sk, Ver: next.Ver}, 0, nil
}

// chromeCallLease takes grant g's one call: at once when none runs; else,
// when no other call waits, it waits its turn up to chromeQueueWait (never
// so late that the call can't run before its deadline); a call that finds
// another already waiting is refused at once.
func (s *Server) chromeCallLease(ctx context.Context, g *Grant) (*browserLease, time.Duration, error) {
	pk, sk := tenantPK(g.Tenant), skChromeCall(g.ID)
	l, left, err := s.takeOneLease(ctx, pk, sk, s.now().Add(chromeCallLeaseFor))
	if !errors.Is(err, errBrowserBusy) {
		return l, left, err
	}
	end := s.now().Add(chromeQueueWait)
	if d, ok := ctx.Deadline(); ok && d.Add(-chromeWaitFor).Before(end) {
		end = d.Add(-chromeWaitFor)
	}
	if !s.now().Before(end) {
		return nil, left, errBrowserBusy
	}
	// The one place in the queue: taken, or the call is a burst's.
	wait, _, err := s.takeOneLease(ctx, pk, skChromeWait(g.ID), end.Add(time.Second))
	if err != nil {
		return nil, left, err
	}
	defer s.dropBrowserLease(context.WithoutCancel(ctx), wait)
	for s.now().Before(end) {
		select {
		case <-ctx.Done():
			return nil, left, errBrowserBusy
		case <-time.After(min(chromePoll, max(end.Sub(s.now()), time.Millisecond))):
		}
		if l, left, err = s.takeOneLease(ctx, pk, sk, s.now().Add(chromeCallLeaseFor)); !errors.Is(err, errBrowserBusy) {
			return l, left, err
		}
	}
	return nil, left, errBrowserBusy
}

// chromeBusyRefusal is a call refused because another of the connection's
// calls runs in the owner's Chrome and one more waits.
func chromeBusyRefusal(left time.Duration) map[string]any {
	secs := max(int(left.Round(time.Second)/time.Second), 1)
	r := browserRefusal(browser.CodeBrowserBusy, fmt.Sprintf("this connection's calls run one at a time in the owner's Chrome, and one is running with another waiting: call again in about %d seconds, after its answer", secs), false)
	r["structuredContent"].(map[string]any)["retry_after"] = secs
	return r
}
