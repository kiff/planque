package kiff

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/trace"
)

// planque's calls to KIFF carry the request's trace onward, as a W3C
// traceparent on the same trace with a span of its own; a call made with no
// trace sends no header.
func TestCallsToKIFFCarryTheTrace(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("traceparent"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := &Client{API: srv.URL, Gateway: srv.URL, HTTP: srv.Client()}
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	ctx := trace.With(context.Background(), id)
	_, _ = c.Me(ctx, "k")
	_, _ = c.Me(context.Background(), "k")
	if len(got) != 2 {
		t.Fatalf("calls: %q", got)
	}
	if p, ok := trace.Parent(got[0]); !ok || p != id || !strings.Contains(got[0], "-"+trace.Span(ctx)+"-") {
		t.Errorf("traced call sent %q, want the trace with this request's span %s as its parent", got[0], trace.Span(ctx))
	}
	if got[1] != "" {
		t.Errorf("untraced call sent %q", got[1])
	}
}
