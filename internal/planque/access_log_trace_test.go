package planque

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/trace"
)

// Every request carries one trace id: its parent's when the caller sent a
// well-formed W3C traceparent, else a fresh one. The access line and every
// line a handler logs with the request's context name it, and the handler
// sees it on its context to send onward.
func TestEveryRequestCarriesOneTraceID(t *testing.T) {
	var logs bytes.Buffer
	s := &Server{Logger: slog.New(trace.Handler{Next: slog.NewJSONHandler(&logs, nil)})}
	var seen string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/accounts/{tenant}/grants/{id}", func(w http.ResponseWriter, r *http.Request) {
		seen = trace.Of(r.Context())
		s.log().InfoContext(r.Context(), "inside")
		w.WriteHeader(http.StatusNoContent)
	})
	h := s.accessLog(mux)
	grant := "grt_AbCd-EfGh_12IjKl"
	path := "/v1/accounts/t1/grants/" + grant
	read := func(header string) (string, []map[string]any) {
		logs.Reset()
		seen = ""
		r := httptest.NewRequest("GET", path, nil)
		if header != "" {
			r.Header.Set("traceparent", header)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		var lines []map[string]any
		for _, l := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, m)
		}
		return seen, lines
	}

	const parent = "4bf92f3577b34da6a3ce929d0e0e4736"
	got, lines := read("00-" + parent + "-00f067aa0ba902b7-01")
	if got != parent || len(lines) != 2 {
		t.Fatalf("the handler saw %q; lines %v", got, lines)
	}
	// One span for the request, its own: never the caller's.
	hex16 := regexp.MustCompile(`^[0-9a-f]{16}$`)
	for _, l := range lines {
		if l["trace"] != parent {
			t.Errorf("%v: not the parent's trace", l)
		}
		if span, _ := l["span"].(string); !hex16.MatchString(span) || span == "00f067aa0ba902b7" || span != lines[0]["span"] {
			t.Errorf("%v: not the request's own span", l)
		}
	}
	if lines[1]["msg"] != "request" || lines[1]["route"] != "GET /v1/accounts/{tenant}/grants/{id}" || lines[1]["grant"] != grant {
		t.Errorf("the access line: %v", lines[1])
	}
	// The caller's span is the line's parent; every key is on the closed list
	// (work design/what-may-be-logged.md §1).
	allowed := map[string]bool{"time": true, "level": true, "msg": true, "trace": true, "span": true, "parent": true,
		"method": true, "route": true, "status": true, "ms": true, "grant": true}
	for _, l := range lines {
		if l["parent"] != "00f067aa0ba902b7" {
			t.Errorf("%v: not the caller's span as parent", l)
		}
		for k := range l {
			if !allowed[k] {
				t.Errorf("%v: %q isn't a field a line may carry", l, k)
			}
		}
	}
	// A path's id that isn't a grant id's shape is logged as bad, never as written.
	path = "/v1/accounts/t1/grants/ben@example.com"
	if _, lines := read(""); lines[len(lines)-1]["grant"] != "bad" || strings.Contains(logs.String(), "ben@example.com") {
		t.Errorf("a path's own words reached the log: %s", logs.String())
	}
	path = "/v1/accounts/t1/grants/" + grant

	// No header, or one that isn't a traceparent: a fresh trace, never the caller's text.
	hex32 := regexp.MustCompile(`^[0-9a-f]{32}$`)
	for _, bad := range []string{"", "00-ben@example.com-00f067aa0ba902b7-01", "00-" + parent + "-00f067aa0ba902b7", "01-" + parent + "-00f067aa0ba902b7-01-ben"} {
		got, lines := read(bad)
		if !hex32.MatchString(got) || got == parent {
			t.Errorf("%q: trace %q", bad, got)
		}
		for _, l := range lines {
			if l["trace"] != got {
				t.Errorf("%q: line %v not on the request's trace %q", bad, l, got)
			}
		}
		if strings.Contains(logs.String(), "ben@example.com") {
			t.Errorf("%q: the caller's header reached the log", bad)
		}
	}
}
