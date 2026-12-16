package browserworker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/trace"
)

// A request planque sends with its traceparent is logged on that trace: one
// line, with the route pattern (never the raw path), the status and the
// caller's span as parent, so a step's worker line joins planque's. A request
// with none, or a malformed one, gets a fresh trace; the caller's header is
// never logged. Health checks and the live view's frames log nothing.
// Plant: the worker's handler served without its trace line.
func TestAWorkerRequestIsLoggedOnTheTraceItsCallerSent(t *testing.T) {
	var buf bytes.Buffer
	sum := sha256.Sum256([]byte("k"))
	s := &Server{KeySHA256: hex.EncodeToString(sum[:]), Logger: slog.New(trace.Handler{Next: slog.NewJSONHandler(&buf, nil)})}
	h := s.Handler()
	serve := func(method, path, tp string) {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set(KeyHeader, "k")
		if tp != "" {
			r.Header.Set(trace.HeaderName, tp)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	lines := func() []map[string]any {
		var out []map[string]any
		for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			var m map[string]any
			if json.Unmarshal([]byte(l), &m) == nil && m["msg"] == "request" {
				out = append(out, m)
			}
		}
		buf.Reset()
		return out
	}
	const tid, parent = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
	serve("GET", "/contract", "00-"+tid+"-"+parent+"-01")
	got := lines()
	if len(got) != 1 || got[0]["trace"] != tid || got[0]["parent"] != parent || got[0]["span"] == "" || got[0]["route"] != "GET /contract" || got[0]["status"] != float64(200) {
		t.Fatalf("a request on planque's trace: %v", got)
	}
	serve("DELETE", "/sessions/s_secretpath", "00-"+tid+"-"+parent+"-01")
	got = lines()
	if len(got) != 1 || got[0]["route"] != "DELETE /sessions/{id}" || strings.Contains(buf.String()+got[0]["route"].(string), "s_secretpath") {
		t.Fatalf("the route pattern, not the path: %v", got)
	}
	for _, tp := range []string{"", "00-" + tid + "-0000000000000000-01", "garbage"} {
		serve("GET", "/contract", tp)
		got = lines()
		if len(got) != 1 || got[0]["trace"] == tid || len(got[0]["trace"].(string)) != 32 || got[0]["parent"] != nil {
			t.Fatalf("traceparent %q: a fresh trace, nothing of the header: %v", tp, got)
		}
	}
	serve("GET", "/healthz", "")
	serve("POST", "/sessions/s_1/frame", "")
	if got = lines(); len(got) != 0 {
		t.Fatalf("health checks and frames log nothing: %v", got)
	}
}
