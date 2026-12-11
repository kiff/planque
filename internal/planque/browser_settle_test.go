package planque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
)

// shortSettle makes a start's wait for the worker short for a test.
func shortSettle(t *testing.T, wait time.Duration) {
	t.Helper()
	w, p := browserSettleWait, browserSettlePoll
	browserSettleWait, browserSettlePoll = wait, 20*time.Millisecond
	t.Cleanup(func() { browserSettleWait, browserSettlePoll = w, p })
}

// gapWorker is the hosted worker in the gap after a session: until a time,
// no task takes a start, because none can be reached or because the fresh
// one says it's settling. With dropped, a start reaches a task and its
// answer is lost instead: the task may have taken it.
type gapWorker struct {
	*fakes.Browser
	mu       sync.Mutex
	until    time.Time
	settling bool
	dropped  bool
	refused  int
}

func (w *gapWorker) gap(d time.Duration, settling bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.until, w.settling, w.refused = time.Now().Add(d), settling, 0
}

func (w *gapWorker) refusals() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.refused
}

func (w *gapWorker) Start(ctx context.Context, start browser.Start) (browser.Session, error) {
	w.mu.Lock()
	left, settling := time.Until(w.until), w.settling
	if left > 0 {
		w.refused++
	}
	w.mu.Unlock()
	if left > 0 {
		if settling {
			return nil, &browser.SettlingError{RetryAfter: int(math.Ceil(left.Seconds()))}
		}
		if w.dropped {
			return nil, fmt.Errorf("%w: read tcp: connection reset by peer", browser.ErrUnreachable)
		}
		return nil, fmt.Errorf("%w: %w: dial tcp: connect: connection refused", browser.ErrUnreachable, browser.ErrNotSent)
	}
	return w.Browser.Start(ctx, start)
}

// asInt is a number from a call's answer, decoded or not.
func asInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return -1
}

func newGapEnv(t *testing.T) (*browserEnv, *gapWorker) {
	e := newBrowserEnv(t)
	w := &gapWorker{Browser: e.b}
	e.s.Browser = w
	return e, w
}

// The taf's two calls in one message: an open, then at once the checkout
// read. The worker's task ended with the open's session, so the checkout
// meets the gap: first no task to reach, then the fresh one settling. It
// waits for the fresh task within the call and runs, with one more session.
func TestAnOpenFollowedAtOnceByACheckoutWaitsForTheFreshWorker(t *testing.T) {
	shortSettle(t, 5*time.Second)
	for _, settling := range []bool{false, true} {
		e, w := newGapEnv(t)
		g := e.connect()
		if out, sc := e.call(g, "browse_open", map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
			t.Fatalf("the open: %s", out)
		}
		w.gap(400*time.Millisecond, settling)
		before, start := e.b.Sessions, time.Now()
		out, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout})
		if code(sc) != "" || sc["total"] != "2.50" || e.b.Sessions != before+1 {
			t.Fatalf("settling %v: the checkout right after the open: %s (sessions %d → %d)", settling, out, before, e.b.Sessions)
		}
		if w.refusals() == 0 || time.Since(start) < 400*time.Millisecond {
			t.Fatalf("settling %v: the checkout didn't meet the gap (%d refusals, %s)", settling, w.refusals(), time.Since(start))
		}
	}
}

// A gap longer than the call may wait: the start fails closed, with nothing
// started or sent, as browser_busy with reason settling and when to try
// again, in the shape the taf's own busy retry reads (refused by the
// connection, sent false, retry_after). Never "browser unavailable".
func TestAGapPastTheWaitFailsClosedAsSettling(t *testing.T) {
	shortSettle(t, 300*time.Millisecond)
	e, w := newGapEnv(t)
	g := e.connect()
	if out, sc := e.call(g, "browse_open", map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	if _, found, _ := e.s.KV.Get(context.Background(), pkBrowsers, skBrowsersEnded); !found {
		t.Fatal("the open's end wasn't recorded")
	}
	w.gap(time.Hour, false)
	before, sent := e.b.Sessions, e.b.Sent()
	out, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout})
	ra := asInt(sc["retry_after"])
	if code(sc) != browser.CodeBrowserBusy || sc["reason"] != browser.ReasonSettling || sc["sent"] != false || sc["refused_by"] != "connection" ||
		ra < 1 || ra > int(browserFreshWorker/time.Second) || !strings.Contains(out, "waiting for the browser") {
		t.Fatalf("a gap past the wait: %s %v", out, sc)
	}
	if e.b.Sessions != before || e.b.Sent() != sent {
		t.Fatalf("a refused start started or sent something: sessions %d → %d, sent %d → %d", before, e.b.Sessions, sent, e.b.Sent())
	}
}

// A worker nobody can reach, with no hosted session planque ended lately,
// is down, as before: a wait is said only where planque can vouch for it.
// An end older than a fresh task's start and spacing counts as none.
func TestAnUnreachableWorkerWithNoRecentEndIsDown(t *testing.T) {
	shortSettle(t, 200*time.Millisecond)
	e, w := newGapEnv(t)
	g := e.connect()
	w.gap(time.Hour, false)
	if out, sc := e.call(g, "browse_open", map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserDown || sc["reason"] != nil {
		t.Fatalf("no end recorded: %s %v", out, sc)
	}
	old, _ := json.Marshal(browserEndedRecord{At: time.Now().Add(-browserFreshWorker - time.Second).UnixMilli()})
	if err := e.s.KV.Put(context.Background(), store.Item{PK: pkBrowsers, SK: skBrowsersEnded, Doc: old}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if out, sc := e.call(g, "browse_open", map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserDown {
		t.Fatalf("an old end: %s %v", out, sc)
	}
	if w.refusals() < 2 {
		t.Fatalf("each call asked the worker again while it waited: %d refusals", w.refusals())
	}
}

// The worker's own word that it's settling is said with its own seconds,
// with no end of planque's recorded (another planque, or a record lost).
func TestTheWorkersOwnSettlingIsSaidWithItsSeconds(t *testing.T) {
	shortSettle(t, 200*time.Millisecond)
	e, w := newGapEnv(t)
	g := e.connect()
	w.gap(45*time.Second, true)
	out, sc := e.call(g, "browse_open", map[string]any{"url": fakes.ShopItem})
	if ra := asInt(sc["retry_after"]); code(sc) != browser.CodeBrowserBusy || sc["reason"] != browser.ReasonSettling || ra < 44 || ra > 45 {
		t.Fatalf("the worker settling: %s %v", out, sc)
	}
}

// A start's wait ends while the call can still answer inside KIFF's forward
// timeout, counting what the account's lease already took: past it, KIFF
// records the call as maybe sent and never sends it again.
func TestTheStartsWaitEndsInsideKIFFsForwardTimeout(t *testing.T) {
	if browserSettleWait+browserCallRoom > kiffForwardTimeout {
		t.Fatalf("a %s wait and %s for the call pass KIFF's %s", browserSettleWait, browserCallRoom, kiffForwardTimeout)
	}
	shortSettle(t, 5*time.Second)
	s := &Server{KV: &store.Memory{}}
	w := &gapWorker{Browser: fakes.NewBrowser()}
	w.gap(time.Hour, false)
	// The lease's wait took all but 300 ms of what the call may spend.
	began := time.Now().Add(-(kiffForwardTimeout - browserCallRoom - 300*time.Millisecond))
	start := time.Now()
	_, err := s.startWhenReady(withCallBegan(context.Background(), began), w, browser.Start{Grant: "grt_x"})
	if !errors.Is(err, browser.ErrUnreachable) || time.Since(start) < 200*time.Millisecond || time.Since(start) > 2*time.Second {
		t.Fatalf("a start late in its call: %v after %s", err, time.Since(start))
	}
	// A request's own deadline ends it too, with the run's room kept.
	ctx, cancel := context.WithTimeout(context.Background(), browserRunNeeds+300*time.Millisecond)
	defer cancel()
	start = time.Now()
	if _, err := s.startWhenReady(ctx, w, browser.Start{Grant: "grt_x"}); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("a start near its deadline: %v after %s", err, time.Since(start))
	}
}

// A settling worker is busy too (errors.Is ErrWorkerBusy), and both of
// planque's busy answers say its own seconds: a taf's call with reason
// settling, and the phone's sign-in view as a 409 browser_busy whose wait is
// the worker's, never a 503 that the browser couldn't start.
func TestASettlingWorkerIsBusyWithItsOwnSeconds(t *testing.T) {
	if !errors.Is(&browser.SettlingError{RetryAfter: 5}, browser.ErrWorkerBusy) {
		t.Fatal("a settling worker isn't ErrWorkerBusy")
	}
	shortSettle(t, 200*time.Millisecond)
	e, w := newGapEnv(t)
	g := e.connect()
	w.gap(45*time.Second, true)
	st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopItem})
	if ra := asInt(out["retry_after"]); st != 409 || out["code"] != browser.CodeBrowserBusy || ra < 44 || ra > 45 {
		t.Fatalf("the sign-in view while the worker settles: %d %v", st, out)
	}
	if _, sc := e.call(g, "browse_open", map[string]any{"url": fakes.ShopItem}); sc["reason"] != browser.ReasonSettling {
		t.Fatalf("a taf's call while the worker settles: %v", sc)
	}
}

// A start that reached a task and lost its answer is never sent again: that
// task may have started the session, and a second start would open another
// one on the next free task, or end the call as busy, with the first left
// open. It's sent once and answered as the browser being down, even right
// after a hosted end.
func TestAStartThatMayHaveBeenTakenIsSentOnce(t *testing.T) {
	shortSettle(t, 2*time.Second)
	e, w := newGapEnv(t)
	g := e.connect()
	if out, sc := e.call(g, "browse_open", map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	w.gap(time.Hour, false)
	w.mu.Lock()
	w.dropped = true
	w.mu.Unlock()
	start := time.Now()
	out, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout})
	if w.refusals() != 1 {
		t.Fatalf("a start that may have been taken was sent %d times", w.refusals())
	}
	if code(sc) == browser.CodeBrowserBusy || sc["reason"] == browser.ReasonSettling || time.Since(start) > time.Second {
		t.Fatalf("a dropped start was answered as a wait: %s %v after %s", out, sc, time.Since(start))
	}
}

// An end record dated after now (another task's clock ahead of this one) is
// no reason to wait: freshWorkerLeft never says more than browserFreshWorker,
// and a record past that counts as none. The start is answered as down, not
// as a settling wait of the record's own length.
func TestAnEndRecordFromTheFutureIsNoWait(t *testing.T) {
	shortSettle(t, 200*time.Millisecond)
	e, w := newGapEnv(t)
	g := e.connect()
	ahead, _ := json.Marshal(browserEndedRecord{At: time.Now().Add(10 * time.Minute).UnixMilli()})
	if err := e.s.KV.Put(context.Background(), store.Item{PK: pkBrowsers, SK: skBrowsersEnded, Doc: ahead}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if left := e.s.freshWorkerLeft(context.Background()); left != 0 {
		t.Fatalf("a record 10 minutes ahead leaves %s to wait", left)
	}
	w.gap(time.Hour, false)
	if out, sc := e.call(g, "browse_open", map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserDown || sc["reason"] != nil {
		t.Fatalf("a record from the future: %s %v", out, sc)
	}
	// One just inside the window still waits, at most browserFreshWorker.
	near, _ := json.Marshal(browserEndedRecord{At: time.Now().UnixMilli()})
	if err := e.s.KV.Put(context.Background(), store.Item{PK: pkBrowsers, SK: skBrowsersEnded, Doc: near}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if left := e.s.freshWorkerLeft(context.Background()); left <= 0 || left > browserFreshWorker {
		t.Fatalf("an end just now leaves %s", left)
	}
}

// The wait is 15 s: inside KIFF's forward timeout with the call's room kept
// (TestTheStartsWaitEndsInsideKIFFsForwardTimeout), and long enough to be
// worth waiting at all. A zero wait would send each start once.
func TestTheSettleWaitIsFifteenSeconds(t *testing.T) {
	if browserSettleWait != 15*time.Second || browserSettlePoll != time.Second {
		t.Fatalf("the wait is %s, asked every %s", browserSettleWait, browserSettlePoll)
	}
}

// A settling worker's own seconds set the wait before the next try: a start
// told "1 s" isn't sent again every poll in between.
func TestAStartWaitsTheWorkersOwnSecondsBeforeTryingAgain(t *testing.T) {
	shortSettle(t, 3*time.Second)
	s := &Server{KV: &store.Memory{}}
	w := &gapWorker{Browser: fakes.NewBrowser()}
	w.gap(300*time.Millisecond, true)
	start := time.Now()
	if _, err := s.startWhenReady(context.Background(), w, browser.Start{Grant: "grt_x"}); err != nil {
		t.Fatalf("the start after the worker settled: %v", err)
	}
	if n := w.refusals(); n != 1 || time.Since(start) < time.Second {
		t.Fatalf("the start was refused %d times in %s: it didn't wait the worker's second", n, time.Since(start))
	}
}
