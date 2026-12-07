package planque

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/store"
)

// pacedWorker is a hosted worker that takes and gives a pace: each start's
// pace is kept, and each session closes with the pace it's given.
type pacedWorker struct {
	contract int
	started  []browser.Pace
	closes   browser.Pace
	sent     browser.Pace
}

func (w *pacedWorker) WorkerContract(context.Context) (int, error) { return w.contract, nil }

func (w *pacedWorker) Start(_ context.Context, st browser.Start) (browser.Session, error) {
	w.started = append(w.started, st.Pace)
	return &pacedSession{w: w}, nil
}

type pacedSession struct{ w *pacedWorker }

func (p *pacedSession) ID() string { return "sess" }
func (p *pacedSession) Open(context.Context, string) (browser.Page, error) {
	return browser.Page{}, nil
}
func (p *pacedSession) Do(context.Context, browser.Step) (browser.Page, error) {
	return browser.Page{}, nil
}
func (p *pacedSession) Screenshot(context.Context) ([]byte, error) { return nil, nil }
func (p *pacedSession) Input(context.Context, browser.Input) error { return nil }
func (p *pacedSession) Frame(context.Context) ([]byte, error)      { return nil, nil }
func (p *pacedSession) Close(ctx context.Context) ([]byte, error)  { return []byte("{}"), nil }
func (p *pacedSession) Sent() browser.Pace                         { return p.w.sent }
func (p *pacedSession) ClosePace(context.Context) ([]byte, browser.Pace, error) {
	return []byte("{}"), p.w.closes, nil
}

// warmServer is a planque with the warm browser on, its clock at now.
func warmServer(w browser.Worker, now *time.Time) *Server {
	s := &Server{KV: &store.Memory{}, BrowserWarm: true, Browser: w}
	s.Now = func() time.Time { return *now }
	return s
}

func paceRecord(t *testing.T, s *Server) browserPaceRecord {
	t.Helper()
	it, found, err := s.KV.Get(context.Background(), pkBrowsers, skBrowsersLease)
	if err != nil || !found {
		t.Fatalf("the warm browser's record: %v %v", found, err)
	}
	var rec browserPaceRecord
	if err := json.Unmarshal(it.Doc, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// With the warm browser on, one hosted session runs at a time across every
// account: another account's take waits, with the time left, until the
// first session closes; with it off, accounts don't wait on each other.
func TestTheWarmBrowserRunsOneHostedSessionAcrossAccounts(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	w := &pacedWorker{contract: browser.PaceContract}
	s := warmServer(w, &now)
	a, _, err := s.takeBrowserLease(ctx, "t_a", now.Add(time.Minute))
	if err != nil || a.Global == nil {
		t.Fatalf("the first account: %v", err)
	}
	if _, left, err := s.takeBrowserLease(ctx, "t_b", now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) || left < 59*time.Second {
		t.Fatalf("another account while the first runs: %v, %s", err, left)
	}
	// Its own account's lease was let go with the refusal.
	if l, _, err := s.takeBrowserLease(ctx, "t_b", now.Add(time.Minute)); err == nil {
		t.Fatalf("t_b took a session beside t_a's: %+v", l)
	}
	sess, err := s.startHosted(ctx, w, a, browser.Start{Grant: "g_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeHosted(ctx, sess, a, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a)
	if _, _, err := s.takeBrowserLease(ctx, "t_b", now.Add(time.Minute)); err != nil {
		t.Fatalf("another account after the first closed: %v", err)
	}

	off := &Server{KV: &store.Memory{}}
	off.Now = func() time.Time { return now }
	if _, _, err := off.takeBrowserLease(ctx, "t_a", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := off.takeBrowserLease(ctx, "t_b", now.Add(time.Minute)); err != nil {
		t.Fatalf("without the warm browser, another account: %v", err)
	}
}

// A session's pace is handed to the next one, whichever account's: the
// worker's close answer is kept, and the next start carries it.
func TestASessionsPaceIsHandedToTheNextSession(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	last := time.Now().Add(-2 * time.Second).UnixMilli()
	w := &pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"shop.example": last}, sent: browser.Pace{"shop.example": last - 500}}
	s := warmServer(w, &now)
	a, _, err := s.takeBrowserLease(ctx, "t_a", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.startHosted(ctx, w, a, browser.Start{Grant: "g_a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.started[0]) != 0 {
		t.Fatalf("the first session started with a pace: %v", w.started[0])
	}
	if _, err := s.closeHosted(ctx, sess, a, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a)
	if rec := paceRecord(t, s); rec.Taken || rec.Lost != 0 || rec.Pace["shop.example"] != last {
		t.Fatalf("the record after a close: %+v", rec)
	}
	b, _, err := s.takeBrowserLease(ctx, "t_b", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.startHosted(ctx, w, b, browser.Start{Grant: "g_b"}); err != nil {
		t.Fatal(err)
	}
	if got := w.started[1]["shop.example"]; got != last {
		t.Fatalf("the next session started with %v, not the last one's pace", w.started[1])
	}
	// A worker too old to take a pace is never sent one.
	w.contract = browser.PictureContract
	s.worker = workerCheck{}
	if p := s.startPace(ctx, b); p != nil {
		t.Fatalf("a pace for an older worker: %v", p)
	}
}

// planque checks the worker's pace against the hosts it sent the session
// to: one the pace leaves out, or names before planque's own last call
// there, is lost and waits the longest spacing; a host the session never
// went to isn't. A pace too big to be one is ignored, and a time far ahead
// is taken as the longest spacing.
func TestAPaceMissingOrBehindASentHostCountsItLost(t *testing.T) {
	now := time.Now()
	ms := now.UnixMilli()
	late := now.Add(browserPaceSpare).UnixMilli()
	sent := browser.Pace{"kept.example": ms - 1000, "dropped.example": ms - 1000, "earlier.example": ms - 1000}
	worker := browser.Pace{"kept.example": ms - 900, "earlier.example": ms - 5000, "other.example": ms - 100}
	got, lost := checkedPace(browser.Pace{"started.example": ms - 3000}, worker, sent, now)
	if got["kept.example"] != ms-900 || got["other.example"] != ms-100 || got["started.example"] != ms-3000 {
		t.Fatalf("the hosts the worker kept: %v", got)
	}
	if got["dropped.example"] != late || got["earlier.example"] != late {
		t.Fatalf("a dropped host and one moved earlier: %v (want %d)", got, late)
	}
	if len(lost) != 2 {
		t.Fatalf("lost: %v", lost)
	}
	big := browser.Pace{}
	for i := range browser.PaceHosts + 1 {
		big["h"+string(rune('a'+i%26))+time.Duration(i).String()] = ms
	}
	if got, _ := checkedPace(nil, big, nil, now); len(got) != 0 {
		t.Fatalf("a pace over %d hosts was taken: %d", browser.PaceHosts, len(got))
	}
	if got, _ := checkedPace(nil, browser.Pace{"far.example": ms + int64(time.Hour/time.Millisecond)}, nil, now); got["far.example"] > now.Add(2*browserPaceSpare).UnixMilli() {
		t.Fatalf("a time an hour ahead: %v", got)
	}
}

// A session that never handed its pace back leaves the next one waiting the
// longest spacing past it: one dropped after it started, and one whose lease
// lapsed with no drop at all (a planque that stopped). A start that never
// happened leaves the pace as it was, with no wait.
func TestALostPaceMakesTheNextSessionWaitTheLongestSpacing(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	w := &pacedWorker{contract: browser.PaceContract}
	s := warmServer(w, &now)

	a, _, err := s.takeBrowserLease(ctx, "t_a", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a) // never started
	if _, _, err := s.takeBrowserLease(ctx, "t_b", now.Add(time.Minute)); err != nil {
		t.Fatalf("after a lease that never started: %v", err)
	}

	s = warmServer(w, &now)
	a, _, _ = s.takeBrowserLease(ctx, "t_a", now.Add(time.Minute))
	if _, err := s.startHosted(ctx, w, a, browser.Start{Grant: "g_a"}); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a) // started, never closed with its pace
	if _, left, err := s.takeBrowserLease(ctx, "t_b", now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) || left < browserPaceSpare-time.Second {
		t.Fatalf("right after a lost pace: %v, %s", err, left)
	}
	now = now.Add(browserPaceSpare + time.Second)
	if _, _, err := s.takeBrowserLease(ctx, "t_b", now.Add(time.Minute)); err != nil {
		t.Fatalf("past the longest spacing: %v", err)
	}

	// A lease never freed (planque stopped mid-call) lapses by itself, and the
	// next session waits the longest spacing past its end.
	s = warmServer(w, &now)
	if _, _, err := s.takeBrowserLease(ctx, "t_a", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute + time.Second)
	if _, left, err := s.takeBrowserLease(ctx, "t_b", now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) || left < browserPaceSpare-2*time.Second {
		t.Fatalf("right after a lapsed lease: %v, %s", err, left)
	}
	now = now.Add(browserPaceSpare)
	if _, _, err := s.takeBrowserLease(ctx, "t_b", now.Add(time.Minute)); err != nil {
		t.Fatalf("past the lapsed lease and the longest spacing: %v", err)
	}
}

// Only a session's close answer writes the pace: taking the lease, a start
// (whatever the start carries) and a drop leave it as the last close left
// it.
func TestOnlyACloseAnswerWritesThePace(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	last := time.Now().UnixMilli()
	w := &pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"shop.example": last}}
	s := warmServer(w, &now)
	a, _, _ := s.takeBrowserLease(ctx, "t_a", now.Add(time.Minute))
	sess, _ := s.startHosted(ctx, w, a, browser.Start{Grant: "g_a"})
	if _, err := s.closeHosted(ctx, sess, a, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a)
	want := paceRecord(t, s).Pace

	b, _, _ := s.takeBrowserLease(ctx, "t_b", now.Add(time.Minute))
	if got := paceRecord(t, s).Pace; got["shop.example"] != want["shop.example"] || len(got) != len(want) {
		t.Fatalf("taking the lease changed the pace: %v", got)
	}
	if _, err := s.startHosted(ctx, w, b, browser.Start{Grant: "g_b", Pace: browser.Pace{"shop.example": 1, "forged.example": last}}); err != nil {
		t.Fatal(err)
	}
	if got := w.started[1]; got["forged.example"] != 0 || got["shop.example"] != last {
		t.Fatalf("a start's own pace went to the worker: %v", got)
	}
	if got := paceRecord(t, s).Pace; got["forged.example"] != 0 || got["shop.example"] != last {
		t.Fatalf("a start wrote the pace: %v", got)
	}
	s.dropBrowserLease(ctx, b)
	if got := paceRecord(t, s).Pace; got["shop.example"] != last || len(got) != 1 {
		t.Fatalf("a drop wrote the pace: %v", got)
	}
}

// pacedChecker is a worker that runs health checks with a pace.
type pacedChecker struct {
	pacedWorker
	got browser.Pace
	res browser.Pace
}

func (c *pacedChecker) Health(_ context.Context, chk browser.HealthCheck) (browser.HealthResult, error) {
	c.got = chk.Pace
	return browser.HealthResult{Verdict: browser.HealthUnknown, Pace: c.res}, nil
}

// A sign-in health check opens a page in a task as a session does: it takes
// the warm browser's lease, starts with the pace, and hands its own on,
// checked against the one page it opened.
func TestAHealthCheckTakesAndHandsOnThePace(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	last := time.Now().Add(-time.Second).UnixMilli()
	c := &pacedChecker{pacedWorker: pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"shop.example": last}}}
	s := warmServer(c, &now)
	a, _, _ := s.takeBrowserLease(ctx, "t_a", now.Add(time.Minute))
	sess, _ := s.startHosted(ctx, c, a, browser.Start{Grant: "g_a"})
	if _, err := s.closeHosted(ctx, sess, a, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a)

	g := &Grant{ID: "g_b", Tenant: "t_b"}
	c.res = browser.Pace{"shop.example": last, "mail.example": time.Now().UnixMilli()}
	s.runHealth(ctx, g, "mail.example", HealthPage{URL: "https://mail.example/account", Shows: "Inbox"}, []byte(`{"cookies":[]}`), 0)
	if c.got["shop.example"] != last {
		t.Fatalf("the check started with %v, not the last session's pace", c.got)
	}
	rec := paceRecord(t, s)
	if rec.Taken || rec.Lost != 0 || rec.Pace["mail.example"] != c.res["mail.example"] {
		t.Fatalf("the record after a check: %+v", rec)
	}
	// A check whose pace leaves out the page it opened: that host is lost.
	c.res = browser.Pace{"shop.example": last}
	s.runHealth(ctx, g, "mail.example", HealthPage{URL: "https://mail.example/account", Shows: "Inbox"}, []byte(`{"cookies":[]}`), 0)
	if got := paceRecord(t, s).Pace["mail.example"]; got < time.Now().Add(browserPaceSpare-2*time.Second).UnixMilli() {
		t.Fatalf("a check's own page left out of its pace wasn't counted lost: %d", got)
	}
}
