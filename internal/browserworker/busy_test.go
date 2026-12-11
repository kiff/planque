package browserworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

type startErr struct{ err error }

func (w startErr) Start(context.Context, browser.Start) (browser.Session, error) {
	return nil, w.err
}

// Each way this worker refuses a start as busy reaches planque's client as
// browser.ErrWorkerBusy, so planque answers it as a wait: a fresh task still
// keeping a site's spacing, a task whose one session is taken, and the
// in-process worker at its most sessions. A start that fails for another
// reason doesn't.
func TestEveryBusyRefusalReachesPlanqueAsErrWorkerBusy(t *testing.T) {
	sum := sha256.Sum256([]byte("worker-key"))
	key := hex.EncodeToString(sum[:])
	cases := []struct {
		name string
		srv  *Server
		busy bool
	}{
		{"a fresh task keeping a site's spacing", &Server{Local: wallWorker{}, KeySHA256: key, Idle: time.Minute, NotBefore: time.Now().Add(time.Minute)}, true},
		{"the in-process worker at its most sessions", &Server{Local: startErr{ErrBusy}, KeySHA256: key, Idle: time.Minute}, true},
		{"a browser that couldn't start", &Server{Local: startErr{errors.New("chromium exited")}, KeySHA256: key, Idle: time.Minute}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := httptest.NewServer(c.srv.Handler())
			t.Cleanup(api.Close)
			t.Cleanup(func() { c.srv.Shutdown(context.Background()) })
			cl := &browser.Client{URL: api.URL, Key: "worker-key"}
			_, err := cl.Start(context.Background(), browser.Start{Grant: "grt_a"})
			if err == nil {
				t.Fatal("the start was taken")
			}
			if got := errors.Is(err, browser.ErrWorkerBusy); got != c.busy {
				t.Fatalf("errors.Is(%q, ErrWorkerBusy) = %v, want %v", err, got, c.busy)
			}
		})
	}

	// A task's one session taken: the second start is busy.
	srv := &Server{Local: wallWorker{}, KeySHA256: key, Idle: time.Minute, OneSession: true}
	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)
	t.Cleanup(func() { srv.Shutdown(context.Background()) })
	cl := &browser.Client{URL: api.URL, Key: "worker-key"}
	if _, err := cl.Start(context.Background(), browser.Start{Grant: "grt_a"}); err != nil {
		t.Fatalf("the task's first start: %v", err)
	}
	if _, err := cl.Start(context.Background(), browser.Start{Grant: "grt_b"}); !errors.Is(err, browser.ErrWorkerBusy) {
		t.Fatalf("a start after the task's one session: %v, want ErrWorkerBusy", err)
	}
}
