package planque

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

// paceTestDomains are the domains these tests' hosts are paced under.
var paceTestDomains = []string{"shop.example", "mail.example", "forged.example", "clinic.example", "other.example", "pay.example", "kept.example"}

// paceView is the hosts' slots, as a pace.
type paceView struct{ Pace browser.Pace }

func paceRecord(t *testing.T, s *Server) paceView {
	t.Helper()
	out := browser.Pace{}
	for _, d := range paceTestDomains {
		items, err := s.KV.Query(context.Background(), pkPacePrefix+d, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			var slot paceSlot
			if err := json.Unmarshal(it.Doc, &slot); err != nil {
				t.Fatal(err)
			}
			out[it.SK] = slot.Last
		}
	}
	return paceView{Pace: out}
}

// siteRecord is domain's lease record, and its end.
func siteRecord(t *testing.T, s *Server, domain string) (siteLeaseRecord, int64) {
	t.Helper()
	it, found, err := s.KV.Get(context.Background(), pkSite(domain), skSiteLease)
	if err != nil {
		t.Fatal(err)
	}
	var rec siteLeaseRecord
	if found {
		if err := json.Unmarshal(it.Doc, &rec); err != nil {
			t.Fatal(err)
		}
	}
	return rec, it.Lease
}

// With the warm browser on, one hosted session runs at a time on a site,
// across every account: another account's take of that site waits, with
// the time left, until the first session closes, while a session on
// another site runs at once; with it off, accounts don't wait on each
// other.
func TestTheWarmBrowserRunsOneHostedSessionPerSiteAcrossAccounts(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	w := &pacedWorker{contract: browser.PaceContract}
	s := warmServer(w, &now)
	shop := []string{"shop.example"}
	a, _, err := s.takeBrowserLease(ctx, "t_a", shop, now.Add(time.Minute))
	if err != nil || a.Sites == nil || len(a.Sites.Held) != 1 {
		t.Fatalf("the first account: %v", err)
	}
	if _, left, err := s.takeBrowserLease(ctx, "t_b", []string{"www.shop.example"}, now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) || left < 59*time.Second || left > time.Minute {
		t.Fatalf("another account on the same site while the first runs: %v, %s", err, left)
	}
	// Its own account's lease was let go with the refusal: another site
	// takes it at once.
	c, _, err := s.takeBrowserLease(ctx, "t_b", []string{"other.example"}, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("another account on another site: %v", err)
	}
	s.dropBrowserLease(ctx, c)
	sess, err := s.startHosted(ctx, w, a, browser.Start{Grant: "g_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeHosted(ctx, sess, a, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a)
	if _, _, err := s.takeBrowserLease(ctx, "t_b", shop, now.Add(time.Minute)); err != nil {
		t.Fatalf("another account after the first closed: %v", err)
	}

	off := &Server{KV: &store.Memory{}}
	off.Now = func() time.Time { return now }
	if _, _, err := off.takeBrowserLease(ctx, "t_a", shop, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := off.takeBrowserLease(ctx, "t_b", shop, now.Add(time.Minute)); err != nil {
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
	a, _, err := s.takeBrowserLease(ctx, "t_a", []string{"lease-a.example"}, now.Add(time.Minute))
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
	if rec := paceRecord(t, s); rec.Pace["shop.example"] != last {
		t.Fatalf("the slots after a close: %+v", rec)
	}
	b, _, err := s.takeBrowserLease(ctx, "t_b", []string{"lease-b.example"}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.startHosted(ctx, w, b, browser.Start{Grant: "g_b", Sites: []string{"shop.example"}}); err != nil {
		t.Fatal(err)
	}
	if got := w.started[1]["shop.example"]; got != last {
		t.Fatalf("the next session started with %v, not the last one's pace", w.started[1])
	}
	// A worker too old to take a pace is never sent one.
	w.contract = browser.PictureContract
	s.worker = workerCheck{}
	if p := s.startPace(ctx, b, paceReach{Sites: []string{"shop.example"}}); p != nil {
		t.Fatalf("a pace for an older worker: %v", p)
	}
}

// planque checks the worker's pace against the hosts it sent the session
// to: one the pace leaves out, or names before planque's own last call
// there, is lost and waits the longest spacing; a host the session never
// went to isn't. A pace too big to be one is ignored, and a time ahead of
// planque's now is taken as now: a worker can't stall a host.
func TestAPaceMissingOrBehindASentHostCountsItLost(t *testing.T) {
	now := time.Now()
	ms := now.UnixMilli()
	late := now.Add(browserPaceSpare).UnixMilli()
	sent := browser.Pace{"kept.example": ms - 1000, "dropped.example": ms - 1000, "earlier.example": ms - 1000}
	worker := browser.Pace{"kept.example": ms - 900, "earlier.example": ms - 5000, "other.example": ms - 100}
	got, lost := checkedPace(browser.Pace{"started.example": ms - 3000}, worker, sent, paceReach{Sites: []string{"other.example"}}, now)
	if got["kept.example"] != ms-900 || got["other.example"] != ms-100 || got["started.example"] != ms-3000 {
		t.Fatalf("the hosts the worker kept: %v", got)
	}
	if got["dropped.example"] != late || got["earlier.example"] != late {
		t.Fatalf("a dropped host and one moved earlier: %v (want %d)", got, late)
	}
	if len(lost) != 2 {
		t.Fatalf("lost: %v", lost)
	}
	// Every host is within the session's reach, so the cap alone decides: the most hosts a pace may carry are kept, one more
	// and none are.
	big := browser.Pace{}
	for i := range browser.PaceHosts {
		big["h"+string(rune('a'+i%26))+time.Duration(i).String()+".example"] = ms
	}
	if got, _ := checkedPace(nil, big, nil, paceReach{Sites: []string{"example"}}, now); len(got) != browser.PaceHosts {
		t.Fatalf("a pace of %d hosts, all within reach: %d kept", browser.PaceHosts, len(got))
	}
	big["one-more.example"] = ms
	if got, _ := checkedPace(nil, big, nil, paceReach{Sites: []string{"example"}}, now); len(got) != 0 {
		t.Fatalf("a pace over %d hosts was taken: %d", browser.PaceHosts, len(got))
	}
	if got, _ := checkedPace(nil, browser.Pace{"far.example": ms + int64(time.Hour/time.Millisecond)}, nil, paceReach{Sites: []string{"far.example"}}, now); got["far.example"] != ms {
		t.Fatalf("a time an hour ahead wasn't kept at planque's now: %v", got)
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
	shop := []string{"shop.example"}

	a, _, err := s.takeBrowserLease(ctx, "t_a", shop, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a) // never started
	if _, _, err := s.takeBrowserLease(ctx, "t_b", shop, now.Add(time.Minute)); err != nil {
		t.Fatalf("after a lease that never started: %v", err)
	}

	s = warmServer(w, &now)
	a, _, _ = s.takeBrowserLease(ctx, "t_a", shop, now.Add(time.Minute))
	if _, err := s.startHosted(ctx, w, a, browser.Start{Grant: "g_a"}); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a) // started, never closed with its pace
	if _, left, err := s.takeBrowserLease(ctx, "t_b", shop, now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) || left < browserPaceSpare-time.Second {
		t.Fatalf("right after a lost pace: %v, %s", err, left)
	}
	now = now.Add(browserPaceSpare + time.Second)
	if _, _, err := s.takeBrowserLease(ctx, "t_b", shop, now.Add(time.Minute)); err != nil {
		t.Fatalf("past the longest spacing: %v", err)
	}

	// A lease never freed (planque stopped mid-call) lapses by itself, and the
	// next session waits the longest spacing past its end.
	s = warmServer(w, &now)
	if _, _, err := s.takeBrowserLease(ctx, "t_a", shop, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute + time.Second)
	if _, left, err := s.takeBrowserLease(ctx, "t_b", shop, now.Add(time.Minute)); !errors.Is(err, errBrowserBusy) || left < browserPaceSpare-2*time.Second {
		t.Fatalf("right after a lapsed lease: %v, %s", err, left)
	}
	now = now.Add(browserPaceSpare)
	if _, _, err := s.takeBrowserLease(ctx, "t_b", shop, now.Add(time.Minute)); err != nil {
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
	a, _, _ := s.takeBrowserLease(ctx, "t_a", []string{"lease-a.example"}, now.Add(time.Minute))
	sess, _ := s.startHosted(ctx, w, a, browser.Start{Grant: "g_a", Sites: []string{"shop.example"}})
	if _, err := s.closeHosted(ctx, sess, a, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a)
	want := paceRecord(t, s).Pace

	b, _, _ := s.takeBrowserLease(ctx, "t_b", []string{"lease-b.example"}, now.Add(time.Minute))
	if got := paceRecord(t, s).Pace; got["shop.example"] != want["shop.example"] || len(got) != len(want) {
		t.Fatalf("taking the lease changed the pace: %v", got)
	}
	if _, err := s.startHosted(ctx, w, b, browser.Start{Grant: "g_b", Sites: []string{"shop.example", "forged.example"}, Pace: browser.Pace{"shop.example": 1, "forged.example": last}}); err != nil {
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
	// loads are the hosts the check loads a page on: each is stamped in
	// its pace when the check runs, as a worker does, after planque sent it.
	loads []string
}

func (c *pacedChecker) Health(_ context.Context, chk browser.HealthCheck) (browser.HealthResult, error) {
	c.got = chk.Pace
	for _, host := range c.loads {
		c.res[host] = time.Now().UnixMilli()
	}
	return browser.HealthResult{Verdict: browser.HealthUnknown, Pace: c.res}, nil
}

// A sign-in health check opens a page in a task as a session does: it takes
// the warm browser's lease, starts with the pace of its own site (and no
// other host), and hands its own on, checked against the one page it
// opened.
func TestAHealthCheckTakesAndHandsOnThePace(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	last := time.Now().Add(-time.Second).UnixMilli()
	c := &pacedChecker{pacedWorker: pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"shop.example": last, "mail.example": last}}}
	s := warmServer(c, &now)
	a, _, _ := s.takeBrowserLease(ctx, "t_a", []string{"lease-a.example"}, now.Add(time.Minute))
	sess, _ := s.startHosted(ctx, c, a, browser.Start{Grant: "g_a", Sites: []string{"shop.example", "mail.example"}})
	if _, err := s.closeHosted(ctx, sess, a, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a)

	g := &Grant{ID: "g_b", Tenant: "t_b"}
	c.res, c.loads = browser.Pace{"shop.example": last}, []string{"mail.example"}
	s.runHealth(ctx, g, "mail.example", HealthPage{URL: "https://mail.example/account", Shows: "Inbox"}, []byte(`{"cookies":[]}`), 0)
	if c.got["mail.example"] != last || len(c.got) != 1 {
		t.Fatalf("the check started with %v, not the last session's pace for its own site alone", c.got)
	}
	rec := paceRecord(t, s)
	if rec.Pace["mail.example"] != c.res["mail.example"] || rec.Pace["shop.example"] != last {
		t.Fatalf("the slots after a check: %+v", rec)
	}
	if site, end := siteRecord(t, s, "mail.example"); site.Taken || site.Lost != 0 || end != 0 {
		t.Fatalf("the check's site after it: %+v until %d", site, end)
	}
	// A check whose pace leaves out the page it opened: that host is lost.
	c.res, c.loads = browser.Pace{"shop.example": last}, nil
	s.runHealth(ctx, g, "mail.example", HealthPage{URL: "https://mail.example/account", Shows: "Inbox"}, []byte(`{"cookies":[]}`), 0)
	if got := paceRecord(t, s).Pace["mail.example"]; got < time.Now().Add(browserPaceSpare-2*time.Second).UnixMilli() {
		t.Fatalf("a check's own page left out of its pace wasn't counted lost: %d", got)
	}
}

// readWorker is a worker task over HTTP that spaces only page loads, as the
// real one does: an open, and a step that moves to another host. Reads,
// view acts and steps that stay on the host move no host's last page.
type readWorker struct {
	mu   sync.Mutex
	at   browser.Pace
	page string
}

func (w *readWorker) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	rw.Header().Set("Content-Type", "application/json")
	load := func(u string) {
		if w.at == nil {
			w.at = browser.Pace{}
		}
		w.at[browser.PaceKey(u)] = time.Now().UnixMilli()
		w.page = u
	}
	var in struct {
		URL  string `json:"url"`
		Step struct {
			Click string `json:"click"`
		} `json:"step"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	switch {
	case r.URL.Path == "/contract":
		_ = json.NewEncoder(rw).Encode(map[string]int{"contract": browser.PaceContract})
	case r.URL.Path == "/sessions":
		rw.WriteHeader(http.StatusCreated)
		_, _ = rw.Write([]byte(`{"session":"s1"}`))
	case strings.HasSuffix(r.URL.Path, "/open"):
		load(in.URL)
		_ = json.NewEncoder(rw).Encode(map[string]any{"page": map[string]string{"url": w.page}})
	case strings.HasSuffix(r.URL.Path, "/step"):
		if in.Step.Click == "pay-link" {
			// A link to another host: a page load.
			load("https://pay.example/")
		} else if strings.HasSuffix(w.page, "/cart") {
			// A page script's move within the host: no load to space.
			w.page = strings.TrimSuffix(w.page, "/cart") + "/checkout"
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"page": map[string]string{"url": w.page}})
	case strings.HasSuffix(r.URL.Path, "/tree"), strings.HasSuffix(r.URL.Path, "/view"):
		_ = json.NewEncoder(rw).Encode(map[string]any{"answer": map[string]string{"url": w.page}})
	case strings.HasSuffix(r.URL.Path, "/page"):
		_ = json.NewEncoder(rw).Encode(map[string]any{"page": map[string]string{"url": w.page}})
	case r.Method == http.MethodDelete:
		_ = json.NewEncoder(rw).Encode(map[string]any{"state": map[string]any{}, "pace": w.at})
	default:
		_, _ = rw.Write([]byte(`{}`))
	}
}

// A session that opens a page, reads it, acts on it and moves within the
// host loses nothing: the worker's pace names each host it loaded no
// earlier than planque's own record, so the next session isn't held. A step
// to another host is a load the record names, and the worker's pace has it.
func TestASessionThatReadsAndActsLosesNothing(t *testing.T) {
	ctx := context.Background()
	w := &readWorker{}
	srv := httptest.NewServer(w)
	defer srv.Close()
	c := &browser.Client{URL: srv.URL, Key: "k"}
	now := time.Now()
	s := warmServer(c, &now)
	l, _, err := s.takeBrowserLease(ctx, "t_a", []string{"lease-a.example"}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.startHosted(ctx, c, l, browser.Start{Grant: "g_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Open(ctx, "https://shop.example/cart"); err != nil {
		t.Fatal(err)
	}
	opened := w.at["shop.example"]
	time.Sleep(5 * time.Millisecond)
	if _, err := sess.(browser.TreeReader).ReadPage(ctx, browser.TreeRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.(browser.Looker).Look(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Do(ctx, browser.Step{Click: "c1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Do(ctx, browser.Step{Click: "pay-link"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeHosted(ctx, sess, l, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, l)
	rec := paceRecord(t, s)
	if rec.Pace["shop.example"] != opened {
		t.Fatalf("a host read and acted on was handed on as lost: %d, opened at %d", rec.Pace["shop.example"], opened)
	}
	if rec.Pace["pay.example"] != w.at["pay.example"] || rec.Pace["pay.example"] == 0 {
		t.Fatalf("the host a step moved to: %v", rec.Pace)
	}
	// The next session isn't held.
	if _, _, err := s.takeBrowserLease(ctx, "t_b", []string{"lease-b.example"}, now.Add(time.Minute)); err != nil {
		t.Fatalf("the next session after one that lost nothing: %v", err)
	}
}

// A worker's pace never moves a host earlier than the pace the session
// started with: a host this session never opened, which the record of what
// planque sent can't vouch for, keeps the later time.
func TestAWorkersPaceNeverMovesAHostEarlier(t *testing.T) {
	now := time.Now()
	started := now.Add(-10 * time.Second).UnixMilli()
	out, lost := checkedPace(browser.Pace{"shop.example": started}, browser.Pace{"shop.example": now.Add(-40 * time.Second).UnixMilli()}, browser.Pace{}, paceReach{Sites: []string{"shop.example"}}, now)
	if out["shop.example"] != started || len(lost) != 0 {
		t.Fatalf("a worker's earlier time for a host never opened: %v, lost %v", out, lost)
	}
}

// A site's record planque can't read is a pace it doesn't have: the next take
// waits the longest spacing past that lease's end, as after a lost pace.
func TestAnUnreadablePaceRecordWaitsTheLongestSpacing(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	s := warmServer(&pacedWorker{contract: browser.PaceContract}, &now)
	ended := now.Add(-time.Second)
	if err := s.KV.Put(ctx, store.Item{PK: pkSite("shop.example"), SK: skSiteLease, Doc: []byte("{not json"), Ver: 1, Lease: ended.UnixMilli()}, store.Cond{NotExists: true}); err != nil {
		t.Fatal(err)
	}
	_, wait, err := s.takeSiteLeases(ctx, []string{"shop.example"}, now.Add(time.Minute))
	if !errors.Is(err, errBrowserBusy) || wait < browserPaceSpare-2*time.Second {
		t.Fatalf("an unreadable record: %v, wait %v", err, wait)
	}
	now = ended.Add(browserPaceSpare + time.Second)
	if _, _, err := s.takeSiteLeases(ctx, []string{"shop.example"}, now.Add(time.Minute)); err != nil {
		t.Fatalf("after the longest spacing: %v", err)
	}
}

// resumingWorker is a paced worker whose sessions another request resumes,
// as the sign-in view's are.
type resumingWorker struct{ *pacedWorker }

func (w resumingWorker) Resume(context.Context, string) (browser.Session, error) {
	return &pacedSession{w: w.pacedWorker}, nil
}

// The sign-in view's site is in planque's record of what it sent: the
// owner's own inputs name no page planque saw, so a view whose worker hands
// back a pace without its site counts that site lost, at the view's end as
// at its Done.
func TestASignInViewsSiteIsCheckedAtItsClose(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	w := resumingWorker{&pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"other.example": now.UnixMilli()}}}
	s := warmServer(w, &now)
	g := &Grant{ID: "g_a", Tenant: "t_a"}
	lease, _, err := s.takeBrowserLease(ctx, g.Tenant, []string{"shop.example"}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	s.startPace(ctx, lease, paceReach{Sites: []string{"shop.example"}})
	rec := signInRecord{TokenSHA256: "t", Session: "sess", Site: "shop.example", SiteAt: time.Now().Add(-time.Second), Expires: now.Add(time.Minute), Lease: lease}
	if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skBrowserSignIn(g.ID)}, rec, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	s.dropSignIn(ctx, g)
	if got := paceRecord(t, s).Pace["shop.example"]; got < time.Now().Add(browserPaceSpare-2*time.Second).UnixMilli() {
		t.Fatalf("the view's site, left out of the worker's pace, wasn't counted lost: %d", got)
	}
}

// The same at the view's Done, through its route: the owner's Done closes
// the session, and the site the worker's pace leaves out counts lost.
func TestASignInViewsSiteIsCheckedAtItsDone(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	w := resumingWorker{&pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"other.example": now.UnixMilli()}}}
	s := warmServer(w, &now)
	s.BrowserOffer = BrowserOffer{All: true}
	g := &Grant{ID: "g_a", Tenant: "t_a", Status: StatusConnected}
	if err := s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	lease, _, err := s.takeBrowserLease(ctx, g.Tenant, []string{"shop.example"}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	s.startPace(ctx, lease, paceReach{Sites: []string{"shop.example"}})
	const token = "view-token"
	rec := signInRecord{TokenSHA256: tokenHash(token), Session: "sess", Site: "shop.example", SiteAt: time.Now().Add(-time.Second), Expires: now.Add(time.Minute), Lease: lease}
	if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skBrowserSignIn(g.ID)}, rec, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if err := putDoc(ctx, s.KV, store.Item{PK: pkSignInToken(tokenHash(token)), SK: "-"}, signInToken{Tenant: g.Tenant, Grant: g.ID, Expires: now.Add(time.Minute)}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/browser/view/"+token+"/done", nil)
	req.SetPathValue("token", token)
	rw := httptest.NewRecorder()
	s.browserViewDone(rw, req)
	if rw.Code != http.StatusOK {
		t.Fatalf("done: %d %s", rw.Code, rw.Body)
	}
	if got := paceRecord(t, s).Pace["shop.example"]; got < time.Now().Add(browserPaceSpare-2*time.Second).UnixMilli() {
		t.Fatalf("the view's site, left out of the worker's pace, wasn't counted lost at Done: %d", got)
	}
}

// The record is every account's, and a session is handed only its own
// hosts: account A's session goes to a host that isn't on B's grant, and
// B's session starts without it, while a host they share is handed on.
// planque still keeps A's host, so A's next session there waits.
func TestASessionIsHandedOnlyItsOwnHostsPace(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	last := time.Now().Add(-2 * time.Second).UnixMilli()
	w := &pacedWorker{contract: browser.PaceContract, closes: browser.Pace{"clinic.example": last, "www.shop.example": last}, sent: browser.Pace{"clinic.example": last - 500}}
	s := warmServer(w, &now)
	a, _, err := s.takeBrowserLease(ctx, "t_a", []string{"lease-a.example"}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.startHosted(ctx, w, a, browser.Start{Grant: "g_a", Sites: []string{"clinic.example", "shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.closeHosted(ctx, sess, a, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, a)
	if rec := paceRecord(t, s); rec.Pace["clinic.example"] != last || rec.Pace["www.shop.example"] != last {
		t.Fatalf("planque's record after A's session: %v", rec.Pace)
	}

	b, _, err := s.takeBrowserLease(ctx, "t_b", []string{"lease-b.example"}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	w.closes, w.sent = nil, nil
	sess, err = s.startHosted(ctx, w, b, browser.Start{Grant: "g_b", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.started[1]; len(got) != 1 || got["www.shop.example"] != last {
		t.Fatalf("B's session started with %v: want the shared host alone, never A's other one", got)
	}
	if _, err := s.closeHosted(ctx, sess, b, nil); err != nil {
		t.Fatal(err)
	}
	s.dropBrowserLease(ctx, b)
	if got := paceRecord(t, s).Pace["clinic.example"]; got != last {
		t.Fatalf("A's host left planque's record after B's session: %d", got)
	}

	// A start with no sites is handed nothing.
	c, _, err := s.takeBrowserLease(ctx, "t_c", []string{"lease-c.example"}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if p := s.startPace(ctx, c, paceReach{}); p != nil {
		t.Fatalf("a session with no sites was handed %v", p)
	}
}

// Of a closing session's pace, planque keeps only the hosts the session
// could reach (its sites and their subdomains, its page hosts) or was sent
// to: a host the worker names that's neither, however many, never enters
// the record that the next account's session starts from.
func TestAWorkersHostsOutsideItsSessionAreNotKept(t *testing.T) {
	now := time.Now()
	ms := now.UnixMilli()
	reach := paceReach{Sites: []string{"shop.example"}, PageHosts: []string{"cdn.example"}}
	worker := browser.Pace{
		"shop.example":        ms - 100,
		"www.shop.example":    ms - 200,
		"shop.example:8443":   ms - 250,
		"cdn.example":         ms - 300,
		"img.cdn.example":     ms - 350,
		"badshop.example":     ms - 400,
		"chosen.example":      ms + 60_000,
		"sent-only.example":   ms - 500,
		"shop.example.attack": ms - 600,
	}
	sent := browser.Pace{"sent-only.example": ms - 1000}
	got, lost := checkedPace(nil, worker, sent, reach, now)
	for _, host := range []string{"shop.example", "www.shop.example", "shop.example:8443", "cdn.example", "sent-only.example"} {
		if got[host] != worker[host] {
			t.Errorf("%s, within the session's reach or sent, wasn't kept: %v", host, got)
		}
	}
	for _, host := range []string{"img.cdn.example", "badshop.example", "chosen.example", "shop.example.attack"} {
		if _, ok := got[host]; ok {
			t.Errorf("%s, outside the session's reach and never sent, was kept", host)
		}
	}
	if len(lost) != 0 {
		t.Errorf("lost: %v", lost)
	}
}
