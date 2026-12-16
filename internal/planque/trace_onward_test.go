package planque

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/trace"
)

// planque's two calls to tafs cloud, the picture and GPC yes reads and a
// hand-over's note, carry the request's trace onward with this request's
// span as its parent; a call made with no trace sends no header.
func TestCallsToTafsCloudCarryTheTrace(t *testing.T) {
	var got []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path+" "+r.Header.Get(trace.HeaderName))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	traced := trace.With(context.Background(), id)
	key := func(context.Context) (string, error) { return picturesTestKey, nil }
	notes := &HandNotes{URL: srv.URL + "/v1/planque/hands", Client: srv.Client()}
	for _, ctx := range []context.Context{traced, context.Background()} {
		readYes(ctx, srv.URL+"/v1/planque/pictures", key, srv.Client(), "t_1", "yes")
		_ = notes.post(ctx, []byte(`{}`), "sig")
	}
	if len(got) != 4 {
		t.Fatalf("calls: %q", got)
	}
	for i, g := range got {
		path, sent, _ := strings.Cut(g, " ")
		if i < 2 {
			if p, ok := trace.Parent(sent); !ok || p != id || !strings.Contains(sent, "-"+trace.Span(traced)+"-") {
				t.Errorf("%s: traced call sent %q, want the trace with this request's span %s as its parent", path, sent, trace.Span(traced))
			}
		} else if sent != "" {
			t.Errorf("%s: untraced call sent %q", path, sent)
		}
	}
}
