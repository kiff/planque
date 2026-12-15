package planque

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/browserpool"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
)

// fakeSetter records planque's asks and fails the ones it's told to.
type fakeSetter struct {
	mu          sync.Mutex
	asks        []browserpool.Ask
	failProtect bool
	failAll     bool
}

func (f *fakeSetter) Invoke(_ context.Context, payload []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var a browserpool.Ask
	if err := json.Unmarshal(payload, &a); err != nil {
		return nil, err
	}
	f.asks = append(f.asks, a)
	if f.failAll || (f.failProtect && a.Protect != "") {
		return nil, errors.New("the setter failed")
	}
	return []byte(`{}`), nil
}

func (f *fakeSetter) counts() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	var c []int
	for _, a := range f.asks {
		if a.Count != nil {
			c = append(c, *a.Count)
		}
	}
	return c
}

func (f *fakeSetter) protects() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var p []string
	for _, a := range f.asks {
		if a.Protect != "" {
			p = append(p, a.Protect)
		}
	}
	return p
}

// atTask is a session started on the worker task at addr.
type atTask struct {
	browser.Session
	addr string
}

func (s atTask) ID() string { return s.addr + "/sess1" }

func poolServer(set *fakeSetter) (*Server, *time.Time) {
	// The real clock: the store expires records by it (TTL), so a fixed date
	// would make every record vanish once it's an hour past.
	now := time.Now().Truncate(time.Second)
	// Holds off: a lease is in the pool as soon as it's taken (with holds
	// on, only once its credits are held: TestARefusedHoldNeverRaisesThePool).
	s := &Server{KV: &store.Memory{}, BrowserSetter: set}
	s.Now = func() time.Time { return now }
	return s, &now
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Without a setter, planque keeps no pool record and asks nothing: the
// worker service keeps the count the deploy gave it.
func TestNoSetterKeepsNoPool(t *testing.T) {
	ctx := context.Background()
	s := &Server{KV: &store.Memory{}}
	l, _, err := s.takeBrowserSlot(ctx, "t_a", nil, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if items, _ := s.KV.Query(ctx, browserpool.PK, ""); len(items) != 0 {
		t.Fatalf("pool records: %v", items)
	}
	s.dropBrowserLease(ctx, l)
}

// Each session's start asks for running + spare tasks at once; a close
// lowers the count only once poolLowerEvery has passed since the last ask,
// and never below the sessions still running plus the spare.
func TestThePoolFollowsTheSessionsRunning(t *testing.T) {
	ctx := context.Background()
	set := &fakeSetter{}
	s, now := poolServer(set)
	until := now.Add(5 * time.Minute)
	a, _, err := s.takeBrowserLease(ctx, "t_a", nil, until)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := s.takeBrowserLease(ctx, "t_b", nil, until)
	if err != nil {
		t.Fatal(err)
	}
	if got := set.counts(); !equalInts(got, []int{2, 3}) {
		t.Fatalf("asked %v, want [2 3]", got)
	}
	s.dropBrowserLease(ctx, a)
	if got := set.counts(); !equalInts(got, []int{2, 3}) {
		t.Fatalf("lowered within %s: %v", poolLowerEvery, got)
	}
	*now = now.Add(poolLowerEvery + time.Second)
	s.dropBrowserLease(ctx, b)
	if got := set.counts(); !equalInts(got, []int{2, 3, 1}) {
		t.Fatalf("asked %v, want [2 3 1]", got)
	}
	if n, _ := browserpool.Running(ctx, s.KV, *now); n != 0 {
		t.Fatalf("%d still running", n)
	}
}

// A session that never closes drops out of the count when its lease ends.
func TestALapsedSessionLeavesTheCount(t *testing.T) {
	ctx := context.Background()
	set := &fakeSetter{}
	s, now := poolServer(set)
	if _, _, err := s.takeBrowserLease(ctx, "t_a", nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Minute)
	if n, _ := browserpool.Running(ctx, s.KV, *now); n != 0 {
		t.Fatalf("%d running after its lease", n)
	}
	if _, _, err := s.takeBrowserLease(ctx, "t_b", nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := set.counts(); !equalInts(got, []int{2}) {
		t.Fatalf("asked %v", got)
	}
}

// A started session's task is recorded and protected through the setter,
// named by its run, never by a task planque chose.
func TestAStartedSessionsTaskIsProtected(t *testing.T) {
	ctx := context.Background()
	set := &fakeSetter{}
	s, now := poolServer(set)
	l, _, err := s.takeBrowserLease(ctx, "t_a", nil, now.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	s.poolStarted(ctx, l, atTask{addr: "10.42.1.5:8787"})
	if got := set.protects(); len(got) != 1 || got[0] != l.Run {
		t.Fatalf("protected %v, want [%s]", got, l.Run)
	}
	r, _, err := browserpool.Live(ctx, s.KV, l.Run, *now)
	if err != nil || r.Addr != "10.42.1.5:8787" {
		t.Fatalf("the run's record: %+v, %v", r, err)
	}
}

// While a running session's task isn't protected, the count is never
// lowered: scale-in could stop that session mid-run.
func TestAnUnprotectedTaskKeepsTheCount(t *testing.T) {
	ctx := context.Background()
	set := &fakeSetter{failProtect: true}
	s, now := poolServer(set)
	until := now.Add(5 * time.Minute)
	a, _, _ := s.takeBrowserLease(ctx, "t_a", nil, until)
	b, _, _ := s.takeBrowserLease(ctx, "t_b", nil, until)
	s.poolStarted(ctx, a, atTask{addr: "10.42.1.5:8787"})
	*now = now.Add(poolLowerEvery + time.Second)
	s.dropBrowserLease(ctx, b)
	if got := set.counts(); !equalInts(got, []int{2, 3}) {
		t.Fatalf("lowered with a task unprotected: %v", got)
	}
	set.failProtect = false
	s.dropBrowserLease(ctx, a)
	if got := set.counts(); !equalInts(got, []int{2, 3, 1}) {
		t.Fatalf("asked %v, want [2 3 1]", got)
	}
}

// A setter that fails never fails the session: it runs on the tasks there
// are, and the count is asked again at the next start or close.
func TestAFailingSetterNeverFailsASession(t *testing.T) {
	ctx := context.Background()
	set := &fakeSetter{failAll: true}
	s, now := poolServer(set)
	l, _, err := s.takeBrowserLease(ctx, "t_a", nil, now.Add(5*time.Minute))
	if err != nil || l == nil {
		t.Fatalf("the session: %v", err)
	}
	s.poolStarted(ctx, l, atTask{addr: "10.42.1.5:8787"})
	set.failAll = false
	if _, _, err := s.takeBrowserLease(ctx, "t_b", nil, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := set.counts(); !equalInts(got, []int{2, 3}) {
		t.Fatalf("asked %v, want the failed 2 then 3", got)
	}
}

// With browser holds on, an account has no per-account cap: each session
// holds its own credits, so it runs as many as they pay for. With holds off,
// PLANQUE_BROWSER_SESSIONS still caps it as before.
func TestHoldsOnHaveNoPerAccountCap(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	on := &Server{KV: &store.Memory{}, BrowserHolds: true, BrowserSessions: 1, BrowserSetter: &fakeSetter{}}
	for n := range 12 {
		if _, _, err := on.takeBrowserSlot(ctx, "t_a", nil, now.Add(time.Minute)); err != nil {
			t.Fatalf("holds on: session %d: %v", n+1, err)
		}
	}
	off := &Server{KV: &store.Memory{}, BrowserSessions: 2}
	for range 2 {
		if _, _, err := off.takeBrowserSlot(ctx, "t_a", nil, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := off.takeBrowserSlot(ctx, "t_a", nil, now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) {
		t.Fatalf("holds off: a third session: %v", err)
	}
	// Holds on with no setter keep the cap: a fixed pool can't grow, so one
	// account could otherwise take every task.
	fixed := &Server{KV: &store.Memory{}, BrowserHolds: true, BrowserSessions: 1}
	if _, _, err := fixed.takeBrowserSlot(ctx, "t_a", nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fixed.takeBrowserSlot(ctx, "t_a", nil, now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) {
		t.Fatalf("holds on, no setter: a second session: %v", err)
	}
}

// A session with no per-account cap still frees its record at its close,
// and its sites' leases are still one session at a time on a site.
func TestUncappedSessionsStillTakeTurnsOnASite(t *testing.T) {
	ctx := context.Background()
	s := &Server{KV: &store.Memory{}, BrowserHolds: true, BrowserWarm: true, BrowserSetter: &fakeSetter{}}
	until := time.Now().Add(time.Minute)
	a, _, err := s.takeBrowserSlot(ctx, "t_a", []string{"shop.example"}, until)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.takeBrowserSlot(ctx, "t_a", []string{"shop.example"}, until); err == nil {
		t.Fatal("a second session on the same site at once")
	}
	if _, _, err := s.takeBrowserSlot(ctx, "t_a", []string{"other.example"}, until); err != nil {
		t.Fatalf("another site: %v", err)
	}
	s.dropBrowserLease(ctx, a)
	if _, _, err := s.takeBrowserSlot(ctx, "t_a", []string{"shop.example"}, until); err != nil {
		t.Fatalf("the site after the first closed: %v", err)
	}
}

// taskWorker starts every session on the worker task at addr.
type taskWorker struct{ addr string }

func (w taskWorker) Start(context.Context, browser.Start) (browser.Session, error) {
	return atTask{addr: w.addr}, nil
}

// A session started the way every hosted call starts (startHosted) has its
// task protected: no start path skips it.
func TestEveryHostedStartProtectsItsTask(t *testing.T) {
	ctx := context.Background()
	set := &fakeSetter{}
	s, now := poolServer(set)
	l, _, err := s.takeBrowserLease(ctx, "t_a", nil, now.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.startHosted(ctx, taskWorker{addr: "10.42.2.9:8787"}, l, browser.Start{Grant: "g_1"}); err != nil {
		t.Fatal(err)
	}
	if got := set.protects(); len(got) != 1 || got[0] != l.Run {
		t.Fatalf("protected %v, want [%s]", got, l.Run)
	}
}

// A session whose credits KIFF won't hold never raises the pool: its record
// and the setter's ask come only after the hold, so an account with no
// credits can't push paid tasks up with calls that never start.
func TestARefusedHoldNeverRaisesThePool(t *testing.T) {
	e := holdsEnv(t, 0)
	set := &fakeSetter{}
	e.s.BrowserSetter, e.s.BrowserWarm = set, true
	g := e.connect()
	for range 3 {
		if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != browser.CodeBrowserCredits {
			t.Fatalf("an open with no credits: %v", sc)
		}
	}
	if got := set.counts(); len(got) != 0 {
		t.Fatalf("the setter was asked %v for sessions that never held credits", got)
	}
	if n, _ := browserpool.Running(context.Background(), e.s.KV, e.s.now()); n != 0 {
		t.Fatalf("%d pool records for refused sessions", n)
	}
}

// A session whose credits KIFF held is in the pool: the setter is asked for
// it and the spare as soon as it has its lease.
func TestAHeldSessionIsInThePool(t *testing.T) {
	e := holdsEnv(t, 100)
	set := &fakeSetter{}
	e.s.BrowserSetter, e.s.BrowserWarm = set, true
	g := e.connect()
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("an open with credits: %s %v", out, sc)
	}
	if got := set.counts(); len(got) == 0 || got[0] != 2 {
		t.Fatalf("asked %v, want 2 first (the session and the spare)", got)
	}
}

// A session still starting (its record has no task yet) counts as
// unprotected: the count isn't lowered while it may be starting on a task
// scale-in could stop.
func TestAStartingSessionKeepsTheCount(t *testing.T) {
	ctx := context.Background()
	set := &fakeSetter{}
	s, now := poolServer(set)
	until := now.Add(5 * time.Minute)
	starting, _, _ := s.takeBrowserLease(ctx, "t_a", nil, until)
	done, _, _ := s.takeBrowserLease(ctx, "t_b", nil, until)
	_ = starting
	*now = now.Add(poolLowerEvery + time.Second)
	s.dropBrowserLease(ctx, done)
	if got := set.counts(); !equalInts(got, []int{2, 3}) {
		t.Fatalf("lowered while a session was starting: %v", got)
	}
}

// poolCountingChecker is a worker whose health check reads how many
// sessions the pool counts while it runs.
type poolCountingChecker struct {
	browser.Worker
	s       *Server
	running int
}

func (c *poolCountingChecker) Health(ctx context.Context, _ browser.HealthCheck) (browser.HealthResult, error) {
	n, err := browserpool.Running(ctx, c.s.KV, c.s.now())
	if err != nil {
		return browser.HealthResult{}, err
	}
	c.running = n
	return browser.HealthResult{Verdict: browser.HealthSignedIn}, nil
}

// A health check runs on a worker task like any session, so it's in the
// pool while it runs: the setter is asked for its task, and a lower count
// never takes the task from under it.
func TestAHealthChecksTaskIsInThePool(t *testing.T) {
	ctx := context.Background()
	set := &fakeSetter{}
	s, _ := poolServer(set)
	c := &poolCountingChecker{s: s}
	s.Browser = c
	s.runHealth(ctx, &Grant{ID: "g_a", Tenant: "t_a"}, "mail.example", HealthPage{URL: "https://mail.example/account", Shows: "Inbox"}, []byte(`{"cookies":[]}`), 0)
	if c.running != 1 {
		t.Fatalf("the pool counted %d sessions while the check ran; want 1", c.running)
	}
	if got := set.counts(); len(got) == 0 || got[0] < 1 {
		t.Fatalf("the setter was asked %v for the check's task", got)
	}
}
