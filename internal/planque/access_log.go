package planque

import (
	"bufio"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/kiff/planque/internal/trace"
)

// accessLog writes one line per request once it's answered: the method, the
// route pattern the mux matched (never the raw path or its query, so a
// sign-in's code and state, a confirm code or a key in a URL never reach the
// log), the status, how long it took, and the grant id where the route
// names one. No body or query is read, and of the headers only traceparent:
// the request runs on its parent's trace id when that's a well-formed W3C
// traceparent, else on a fresh one, so every line logged with its context
// names the trace (trace.Handler) and planque's calls onward carry it. The
// caller's header itself is never logged.
func (s *Server) accessLog(next *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ctx, ok := trace.WithParent(r.Context(), r.Header.Get(trace.HeaderName))
		if !ok {
			ctx = trace.With(r.Context(), trace.New())
		}
		r = r.WithContext(ctx)
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		// The mux set r.Pattern, and the path values with it, on r itself.
		route := r.Pattern
		if route == "" {
			route = "(none)"
		}
		attrs := []any{slog.String("method", r.Method), slog.String("route", route), slog.Int("status", sw.code()),
			slog.Int64("ms", time.Since(start).Milliseconds())}
		if strings.Contains(route, "/grants/{id}") {
			attrs = append(attrs, slog.String("grant", grantField(r.PathValue("id"))))
		}
		s.log().InfoContext(r.Context(), "request", attrs...)
	})
}

// grantField is a grant id from a path as a log line may carry it: the id
// when it has a grant id's shape ("grt_" and 16 base64url characters, as
// newGrant makes it), else "bad". The path is the caller's, so anything else
// in it, an address or a word, never reaches the log (work
// design/what-may-be-logged.md §1).
func grantField(id string) string {
	rest, ok := strings.CutPrefix(id, "grt_")
	if !ok || len(rest) != 16 {
		return "bad"
	}
	for _, c := range rest {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "bad"
		}
	}
	return id
}

// statusWriter keeps the status a handler wrote; the response itself passes
// through untouched, streamed or not.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) code() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

// Flush and Hijack keep what the writer underneath can do; Unwrap lets
// http.ResponseController reach it too.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("planque: the response can't be hijacked")
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
