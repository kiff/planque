package browser

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A worker's busy answer (503, its busy words) is ErrWorkerBusy, so planque
// answers it as a wait; a 503 with other words (a browser that couldn't
// start), or the busy words with another status, isn't.
func TestAWorkersBusyAnswerIsErrWorkerBusy(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		body   string
		busy   bool
	}{
		{"busy", http.StatusServiceUnavailable, `{"error":"the browser worker is busy: every session is in use"}`, true},
		{"couldn't start", http.StatusServiceUnavailable, `{"error":"the browser couldn't be started"}`, false},
		{"stopping, other words", http.StatusServiceUnavailable, `{"error":"the browser worker is busy"}`, false},
		{"busy words, not 503", http.StatusInternalServerError, `{"error":"the browser worker is busy: every session is in use"}`, false},
		{"no words", http.StatusServiceUnavailable, ``, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()
			_, err := (&Client{URL: srv.URL, Key: "k"}).Start(context.Background(), Start{Grant: "g", Sites: []string{"shop.example"}})
			if err == nil {
				t.Fatal("started")
			}
			if got := errors.Is(err, ErrWorkerBusy); got != c.busy {
				t.Fatalf("errors.Is(%q, ErrWorkerBusy) = %v, want %v", err, got, c.busy)
			}
		})
	}
}

// With every task busy, the start that comes back is ErrWorkerBusy; with
// one free, it's taken there.
func TestEveryTaskBusyIsErrWorkerBusy(t *testing.T) {
	c, a, b, _ := twoTasks(t)
	a.busy, b.busy = true, true
	if _, err := c.Start(context.Background(), Start{Grant: "g", Sites: []string{"shop.example"}}); !errors.Is(err, ErrWorkerBusy) {
		t.Fatalf("every task busy: %v", err)
	}
	b.busy = false
	if _, err := c.Start(context.Background(), Start{Grant: "g", Sites: []string{"shop.example"}}); err != nil {
		t.Fatalf("one task free: %v", err)
	}
}
