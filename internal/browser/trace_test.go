package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kiff/planque/internal/trace"
)

// planque's calls to its own browser worker carry the request's trace
// onward, as a W3C traceparent on the same trace with this request's span as
// its parent; a call made with no trace sends no header. Both the start (on a
// free task) and a plain request go through the one place that sets it.
func TestCallsToTheBrowserWorkerCarryTheTrace(t *testing.T) {
	var mu sync.Mutex
	got := map[string][]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got[r.URL.Path] = append(got[r.URL.Path], r.Header.Get(trace.HeaderName))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL, Key: "k"}
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	traced := trace.With(context.Background(), id)
	for _, ctx := range []context.Context{traced, context.Background()} {
		_, _ = c.Start(ctx, Start{Grant: "g", Sites: []string{"shop.example"}})
		_, _ = c.WorkerContract(ctx)
	}
	if len(got) < 2 {
		t.Fatalf("paths called: %v", got)
	}
	for path, sent := range got {
		if len(sent) != 2 {
			t.Fatalf("%s: calls %q, want one traced and one not", path, sent)
		}
		if p, ok := trace.Parent(sent[0]); !ok || p != id || !strings.Contains(sent[0], "-"+trace.Span(traced)+"-") {
			t.Errorf("%s: traced call sent %q, want the trace with this request's span %s as its parent", path, sent[0], trace.Span(traced))
		}
		if sent[1] != "" {
			t.Errorf("%s: untraced call sent %q", path, sent[1])
		}
	}
}
