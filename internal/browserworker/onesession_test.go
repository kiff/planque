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
