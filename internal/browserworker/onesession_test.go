package browserworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// oneSessionServer is a worker that serves one session, over its API, and
// says on ended when that session is over.
func oneSessionServer(t *testing.T, idle time.Duration) (*browser.Client, chan struct{}) {
	t.Helper()
	sum := sha256.Sum256([]byte("worker-key"))
	ended := make(chan struct{}, 4)
	srv := &Server{Local: worker(t), KeySHA256: hex.EncodeToString(sum[:]), Idle: idle, OneSession: true,
		Ended: func() { ended <- struct{}{} }}
	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)
	t.Cleanup(func() { srv.Shutdown(context.Background()) })
	return &browser.Client{URL: api.URL, Key: "worker-key"}, ended
}

func endedWithin(t *testing.T, ended chan struct{}, d time.Duration, what string) {
	t.Helper()
	select {
	case <-ended:
	case <-time.After(d):
		t.Fatalf("%s: the worker didn't end", what)
	}
}

// A worker in one-session mode serves one session: a second start, while it
// runs or after it closed, is refused as busy (so planque tries another
// task), and its close ends the worker, once.
func TestAOneSessionWorkerServesOneSessionThenEnds(t *testing.T) {
	c, ended := oneSessionServer(t, time.Minute)
	ctx := context.Background()
	s := shop(t)
	sess, err := c.Start(ctx, browser.Start{Grant: "grt_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Open(ctx, s.URL+"/cart"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(ctx, browser.Start{Grant: "grt_b"}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a second account's start while the first runs: %v", err)
	}
	select {
	case <-ended:
		t.Fatal("the worker ended while its session was open")
	default:
	}
	if _, err := sess.Close(ctx); err != nil {
		t.Fatal(err)
	}
	endedWithin(t, ended, 5*time.Second, "after its session closed")
	if _, err := c.Start(ctx, browser.Start{Grant: "grt_b"}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a start after the one session: %v", err)
	}
	select {
	case <-ended:
		t.Fatal("Ended was called twice")
	case <-time.After(200 * time.Millisecond):
	}
}

// A session left idle (planque died mid-call) is reaped, and that ends the
// worker too.
func TestAOneSessionWorkerEndsWhenItsSessionIsReaped(t *testing.T) {
	c, ended := oneSessionServer(t, 400*time.Millisecond)
	if _, err := c.Start(context.Background(), browser.Start{Grant: "grt_a"}); err != nil {
		t.Fatal(err)
	}
	endedWithin(t, ended, 5*time.Second, "after its idle session was reaped")
}

// Without one-session mode, nothing changes: sessions one after another,
// and the worker never ends.
func TestAWorkerWithoutOneSessionKeepsServing(t *testing.T) {
	sum := sha256.Sum256([]byte("worker-key"))
	called := false
	srv := &Server{Local: worker(t), KeySHA256: hex.EncodeToString(sum[:]), Ended: func() { called = true }}
	api := httptest.NewServer(srv.Handler())
	defer api.Close()
	defer srv.Shutdown(context.Background())
	c := &browser.Client{URL: api.URL, Key: "worker-key"}
	for i := 0; i < 2; i++ {
		sess, err := c.Start(context.Background(), browser.Start{Grant: "grt_a"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sess.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if called {
		t.Fatal("a worker without one-session mode ended")
	}
}

// A fresh one-session worker refuses every start, a health check included,
// until the longest spacing has passed, then serves. It says it's settling,
// with the seconds left (rounded up), so planque waits for it or says the
// browser is getting ready, never that every session is in use.
func TestAFreshWorkerWaitsOutTheSpacingFirst(t *testing.T) {
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: worker(t), KeySHA256: hex.EncodeToString(sum[:]), OneSession: true,
		NotBefore: time.Now().Add(700 * time.Millisecond)}
	api := httptest.NewServer(srv.Handler())
	defer api.Close()
	defer srv.Shutdown(context.Background())
	c := &browser.Client{URL: api.URL, Key: "worker-key"}
	var se *browser.SettlingError
	if _, err := c.Start(context.Background(), browser.Start{Grant: "grt_a"}); !errors.As(err, &se) || se.RetryAfter != 1 || !browser.NotReady(err) {
		t.Fatalf("a start before the spacing passed: %v", err)
	}
	if _, err := c.Health(context.Background(), browser.HealthCheck{Grant: "grt_a", Site: "shop.example", URL: "https://shop.example/", Shows: "x"}); !errors.As(err, &se) || se.RetryAfter != 1 {
		t.Fatalf("a health check before the spacing passed: %v", err)
	}
	// Its body still says busy, with the error an older planque reads.
	req, _ := http.NewRequest(http.MethodPost, api.URL+"/sessions", strings.NewReader(`{"grant":"grt_a"}`))
	req.Header.Set(KeyHeader, "worker-key")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Error    string `json:"error"`
		Settling int    `json:"settling"`
		Retry    *int   `json:"retry_after"`
	}
	_ = json.NewDecoder(res.Body).Decode(&body)
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable || body.Error != ErrBusy.Error() || body.Settling != 1 || body.Retry != nil {
		t.Fatalf("the refusal's body: %d %+v", res.StatusCode, body)
	}
	time.Sleep(800 * time.Millisecond)
	sess, err := c.Start(context.Background(), browser.Start{Grant: "grt_a"})
	if err != nil {
		t.Fatalf("a start after the spacing: %v", err)
	}
	_, _ = sess.Close(context.Background())
}

// A health check opens a site in a browser with a grant's sign-in: it's the
// worker's one session like any start. Refused as busy while a session runs
// and after one ended, and when it's the first, it ends the worker and no
// start follows it.
func TestAHealthCheckIsTheWorkersOneSession(t *testing.T) {
	s, _, _, _ := healthSite(t)
	host := func() string { u, _ := url.Parse(s.URL); return u.Hostname() }()
	check := browser.HealthCheck{Grant: "grt_b", State: signedInState(t, s), Site: host, URL: s.URL + "/account", Shows: "Your account"}
	ctx := context.Background()

	c, ended := oneSessionServer(t, time.Minute)
	sess, err := c.Start(ctx, browser.Start{Grant: "grt_a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Health(ctx, check); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("another account's health check while a session runs: %v", err)
	}
	if _, err := sess.Close(ctx); err != nil {
		t.Fatal(err)
	}
	endedWithin(t, ended, 5*time.Second, "after its session closed")
	if _, err := c.Health(ctx, check); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a health check after the one session: %v", err)
	}

	c, ended = oneSessionServer(t, time.Minute)
	res, err := c.Health(ctx, check)
	if err != nil || res.Verdict != browser.HealthSignedIn {
		t.Fatalf("the first health check: %+v %v", res, err)
	}
	endedWithin(t, ended, 5*time.Second, "after its health check")
	if _, err := c.Start(ctx, browser.Start{Grant: "grt_a"}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a start after a health check: %v", err)
	}
}

// A start that fails after the browser launched (here, a kept state that
// isn't the browser's) may have loaded part of what it was given: it ends
// the worker, and the next start is refused.
func TestAFailedStartEndsTheWorker(t *testing.T) {
	c, ended := oneSessionServer(t, time.Minute)
	ctx := context.Background()
	if _, err := c.Start(ctx, browser.Start{Grant: "grt_a", State: []byte(`["not the browser's state"]`)}); err == nil || strings.Contains(err.Error(), "busy") {
		t.Fatalf("a start with a state that isn't the browser's: %v", err)
	}
	endedWithin(t, ended, 5*time.Second, "after a failed start")
	if _, err := c.Start(ctx, browser.Start{Grant: "grt_b"}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a start after a failed one: %v", err)
	}
}

// plainOneSession is a worker that serves one session and reads as an agent,
// so it takes plain sessions too.
func plainOneSession(t *testing.T, idle time.Duration) (*browser.Client, *Server, chan struct{}) {
	t.Helper()
	sh := newPlainShop(t)
	sh.html("/pen", plainProductPage)
	local, _ := plainLocal(t, sh)
	sum := sha256.Sum256([]byte("worker-key"))
	ended := make(chan struct{}, 4)
	srv := &Server{Local: local, KeySHA256: hex.EncodeToString(sum[:]), Idle: idle, OneSession: true,
		Ended: func() { ended <- struct{}{} }}
	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)
	t.Cleanup(func() { srv.Shutdown(context.Background()) })
	return &browser.Client{URL: api.URL, Key: "worker-key"}, srv, ended
}

var plainStart = browser.Start{Grant: "grt_a", Sites: []string{"shop.test"}, Plain: true}

func notEnded(t *testing.T, ended chan struct{}, what string) {
	t.Helper()
	select {
	case <-ended:
		t.Fatalf("%s: the worker ended", what)
	case <-time.After(200 * time.Millisecond):
	}
}

// A plain look runs no browser, so it isn't the worker's one session: once
// it's closed the same worker takes the next start, and says so. While it's
// open nothing runs beside it. The browser that comes after it is the one
// session: the worker ends with it, as ever.
func TestAPlainLookLeavesTheWorkerItsOneSession(t *testing.T) {
	c, _, ended := plainOneSession(t, time.Minute)
	ctx := context.Background()
	for range 2 {
		look, err := c.Start(ctx, plainStart)
		if err != nil {
			t.Fatal(err)
		}
		if p, err := look.Open(ctx, "https://shop.test/pen"); err != nil || p.Product == nil {
			t.Fatalf("the look: %+v, %v", p, err)
		}
		if _, err := c.Start(ctx, browser.Start{Grant: "grt_b"}); err == nil || !strings.Contains(err.Error(), "busy") {
			t.Fatalf("a start beside an open look: %v", err)
		}
		if look.(browser.Continuing).GoesOn() {
			t.Fatal("the worker goes on, said before the look closed")
		}
		if _, err := look.Close(ctx); err != nil {
			t.Fatal(err)
		}
		if !look.(browser.Continuing).GoesOn() {
			t.Fatal("the worker didn't say that it goes on after a plain look")
		}
		notEnded(t, ended, "after a plain look")
	}
	sess, err := c.Start(ctx, browser.Start{Grant: "grt_b"})
	if err != nil {
		t.Fatalf("a browser right after a plain look: %v", err)
	}
	if _, err := sess.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if sess.(browser.Continuing).GoesOn() {
		t.Fatal("the worker said that it goes on after its one browser session")
	}
	endedWithin(t, ended, 5*time.Second, "after its browser session closed")
	// Attack: a look in the task where a page ran.
	if _, err := c.Start(ctx, plainStart); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a plain look after the one browser session: %v", err)
	}
}

// Attack: a plain look asked of a worker whose browser is open. A page that
// broke out of that browser would be beside another account's look, so it's
// refused as busy.
func TestAPlainLookNeverRunsBesideABrowser(t *testing.T) {
	c, _, _ := plainOneSession(t, time.Minute)
	ctx := context.Background()
	if _, err := c.Start(ctx, browser.Start{Grant: "grt_b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(ctx, plainStart); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a plain look beside a browser: %v", err)
	}
}

// A look left open (planque died mid-call) is reaped, and one that couldn't
// start ran nothing: the worker takes the next start after each.
func TestAPlainLookLeftOpenOrNotStartedKeepsTheWorker(t *testing.T) {
	c, _, ended := plainOneSession(t, 400*time.Millisecond)
	ctx := context.Background()
	bad := plainStart
	bad.HoldSends = true
	if _, err := c.Start(ctx, bad); err == nil {
		t.Fatal("a plain look that holds sends was started")
	}
	notEnded(t, ended, "after a look that couldn't start")
	if _, err := c.Start(ctx, plainStart); err != nil {
		t.Fatalf("a look after one that couldn't start: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		sess, err := c.Start(ctx, browser.Start{Grant: "grt_b"})
		if err == nil {
			_, _ = sess.Close(ctx)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after a look was reaped: %v", err)
		}
	}
	endedWithin(t, ended, 5*time.Second, "after its browser session closed")
}

// A worker that's stopping takes no start, so it never says that it goes on.
func TestAStoppingWorkerDoesntSayItGoesOn(t *testing.T) {
	c, srv, _ := plainOneSession(t, time.Minute)
	ctx := context.Background()
	look, err := c.Start(ctx, plainStart)
	if err != nil {
		t.Fatal(err)
	}
	drained := make(chan bool, 1)
	go func() { drained <- srv.Drain(ctx) }()
	for {
		srv.mu.Lock()
		on := srv.draining
		srv.mu.Unlock()
		if on {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := look.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if look.(browser.Continuing).GoesOn() {
		t.Fatal("a stopping worker said that it goes on")
	}
	if !<-drained {
		t.Fatal("the worker didn't drain")
	}
}
