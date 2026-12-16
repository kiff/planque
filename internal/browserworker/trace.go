package browserworker

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/kiff/planque/internal/trace"
)

// traced serves each request on the trace planque sent in its traceparent,
// or on a fresh one when there's none or it isn't a well-formed W3C one, and
// logs one line once it's answered: the method, the route pattern the mux
// matched (never the raw path), the status and how long it took. With the
// worker's logger under trace.Handler the line names the trace, this
// request's span and planque's span as parent, so a step's worker line joins
// planque's. Of the headers only traceparent is read, and never logged.
// Health checks and the live view's frames are served without a line: they
// come every few seconds and say nothing about a step.
func (s *Server) traced(next *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ctx, ok := trace.WithParent(r.Context(), r.Header.Get(trace.HeaderName))
		if !ok {
			ctx = trace.With(r.Context(), trace.New())
		}
		r = r.WithContext(ctx)
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		switch r.Pattern {
		case "GET /healthz", "POST /sessions/{id}/frame":
			return
		}
		route := r.Pattern
		if route == "" {
			route = "(none)"
		}
		s.log().InfoContext(ctx, "request", slog.String("method", r.Method), slog.String("route", route),
			slog.Int("status", sw.code()), slog.Int64("ms", time.Since(start).Milliseconds()))
	})
}

// statusWriter keeps the status a handler answered with.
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

// Flush lets a streamed answer through, as the writer under it does.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
