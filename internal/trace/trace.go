// Package trace carries one W3C trace id through a request, so a call can be
// followed from the app through tafs cloud, KIFF and planque by one id. It
// holds ids only: a random 32-hex trace id, never a name, an address or text.
//
// A request's traceparent header names its parent's trace; one that isn't a
// well-formed W3C traceparent starts a fresh trace instead, so a caller's text
// never reaches the log. Every line logged with the request's context carries
// trace_id (Handler), and each call onward sends a traceparent with a fresh
// span of its own (Header).
package trace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"strings"
)

// HeaderName is the W3C Trace Context header.
const HeaderName = "traceparent"

type key struct{}

// Parent is the trace id a W3C traceparent names, and whether it's well formed:
// version 2 hex (never ff), trace id 32 lower-case hex not all zeros, parent id
// 16 lower-case hex not all zeros, flags 2 hex. Version 00 has exactly these
// four fields; a later version may add more after them.
func Parent(h string) (string, bool) {
	parts := strings.Split(h, "-")
	if len(parts) < 4 {
		return "", false
	}
	ver, id, parent, flags := parts[0], parts[1], parts[2], parts[3]
	if !lowerHex(ver, 2) || ver == "ff" || (ver == "00" && len(parts) != 4) {
		return "", false
	}
	if !lowerHex(id, 32) || id == strings.Repeat("0", 32) || !lowerHex(parent, 16) || parent == strings.Repeat("0", 16) || !lowerHex(flags, 2) {
		return "", false
	}
	return id, true
}

// New is a fresh random trace id.
func New() string {
	for {
		id := randomHex(16)
		if id != strings.Repeat("0", 32) {
			return id
		}
	}
}

// With is ctx carrying the trace id; anything but a trace id is left out.
func With(ctx context.Context, id string) context.Context {
	if !lowerHex(id, 32) || id == strings.Repeat("0", 32) {
		return ctx
	}
	return context.WithValue(ctx, key{}, id)
}

// Of is the trace id ctx carries, or "".
func Of(ctx context.Context) string {
	id, _ := ctx.Value(key{}).(string)
	return id
}

// Header is the traceparent for a call onward: this request's trace, a fresh
// span id of this call's own, sampled. "" with no trace.
func Header(ctx context.Context) string {
	id := Of(ctx)
	if id == "" {
		return ""
	}
	span := randomHex(8)
	for span == strings.Repeat("0", 16) {
		span = randomHex(8)
	}
	return "00-" + id + "-" + span + "-01"
}

// Handler puts the context's trace_id on every line logged with it.
type Handler struct{ Next slog.Handler }

func (h Handler) Enabled(ctx context.Context, l slog.Level) bool { return h.Next.Enabled(ctx, l) }

func (h Handler) Handle(ctx context.Context, r slog.Record) error {
	if id := Of(ctx); id != "" {
		r = r.Clone()
		r.AddAttrs(slog.String("trace_id", id))
	}
	return h.Next.Handle(ctx, r)
}

func (h Handler) WithAttrs(a []slog.Attr) slog.Handler { return Handler{Next: h.Next.WithAttrs(a)} }

func (h Handler) WithGroup(name string) slog.Handler { return Handler{Next: h.Next.WithGroup(name)} }

func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("trace: no randomness: " + err.Error())
	}
	return hex.EncodeToString(b)
}
