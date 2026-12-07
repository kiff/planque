package browserworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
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

// A fresh one-session worker refuses every start as busy, a health check
// included, until the longest spacing has passed, then serves.
func TestAFreshWorkerWaitsOutTheSpacingFirst(t *testing.T) {
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: worker(t), KeySHA256: hex.EncodeToString(sum[:]), OneSession: true,
		NotBefore: time.Now().Add(700 * time.Millisecond)}
	api := httptest.NewServer(srv.Handler())
	defer api.Close()
	defer srv.Shutdown(context.Background())
	c := &browser.Client{URL: api.URL, Key: "worker-key"}
	if _, err := c.Start(context.Background(), browser.Start{Grant: "grt_a"}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a start before the spacing passed: %v", err)
	}
	time.Sleep(800 * time.Millisecond)
	sess, err := c.Start(context.Background(), browser.Start{Grant: "grt_a"})
	if err != nil {
		t.Fatalf("a start after the spacing: %v", err)
	}
	_, _ = sess.Close(context.Background())
}
