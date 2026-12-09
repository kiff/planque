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

func drainServer(t *testing.T) (*Server, *browser.Client) {
	t.Helper()
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: worker(t), KeySHA256: hex.EncodeToString(sum[:]), Idle: time.Minute}
	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)
	t.Cleanup(func() { srv.Shutdown(context.Background()) })
	return srv, &browser.Client{URL: api.URL, Key: "worker-key"}
}

// A stopped worker drains: from the stop on, a start is refused as busy,
// while the session already open keeps answering until it closes, and the
// drain ends as soon as it has.
func TestAStoppedWorkerLetsItsOpenSessionFinish(t *testing.T) {
	srv, c := drainServer(t)
	s := shop(t)
	ctx := context.Background()
	sess, err := c.Start(ctx, browser.Start{Grant: "grt_a"})
	if err != nil {
		t.Fatal(err)
	}
	drained := make(chan bool, 1)
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	go func() { drained <- srv.Drain(dctx) }()
	time.Sleep(200 * time.Millisecond)
	if _, err := c.Start(ctx, browser.Start{Grant: "grt_b"}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a start while the worker drains: %v", err)
	}
	if _, err := sess.Open(ctx, s.URL+"/cart"); err != nil {
		t.Fatalf("the open session, cut by the stop: %v", err)
	}
	select {
	case <-drained:
		t.Fatal("the drain ended while a session was open")
	default:
	}
	if _, err := sess.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case ok := <-drained:
		if !ok {
			t.Fatal("the drain says a session outlived it")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the drain didn't end once the session closed")
	}
}

// A session still open when the drain's time is up is left to Shutdown,
// and the drain says so.
func TestADrainEndsOnTimeWithASessionStillOpen(t *testing.T) {
	srv, c := drainServer(t)
	ctx := context.Background()
	if _, err := c.Start(ctx, browser.Start{Grant: "grt_a"}); err != nil {
		t.Fatal(err)
	}
	dctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if srv.Drain(dctx) {
		t.Fatal("the drain says every session ended")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("the drain took %v past its time", d)
	}
}
