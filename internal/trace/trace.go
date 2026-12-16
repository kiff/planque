// Package trace carries one W3C trace id through a request, so a call can be
// followed from the app through tafs cloud, KIFF and planque by one id. It
// holds ids only: a random 32-hex trace id, never a name, an address or text.
//
// A request's traceparent header names its parent's trace; one that isn't a
// well-formed W3C traceparent starts a fresh trace instead, so a caller's text
// never reaches the log. Every line logged with the request's context carries
// trace, and span, this request's own id in the trace (Handler); each call
// onward sends a traceparent naming the trace and that span as its parent
// (Header). The fields are the ones every service logs: trace and span, ids
// only.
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

// ids are a request's trace id, its own span id, and its caller's span id
// when the caller sent one.
type ids struct{ trace, span, parent string }

// Parent is the trace id a W3C traceparent names, and whether it's taken:
// version 00 only, with exactly its four fields, trace id 32 lower-case hex
// not all zeros, parent id 16 lower-case hex not all zeros, flags 2 hex.
// Anything else starts a fresh trace (work design/what-may-be-logged.md §3).
func Parent(h string) (string, bool) {
	id, _, ok := parse(h)
	return id, ok
}

// ParentSpan is the caller's span a traceparent Parent takes names, or "".
func ParentSpan(h string) string {
	_, span, ok := parse(h)
	if !ok {
		return ""
	}
	return span
}

func parse(h string) (string, string, bool) {
	parts := strings.Split(h, "-")
	if len(parts) != 4 {
		return "", "", false
	}
	ver, id, parent, flags := parts[0], parts[1], parts[2], parts[3]
	if ver != "00" {
		return "", "", false
	}
	if !lowerHex(id, 32) || id == strings.Repeat("0", 32) || !lowerHex(parent, 16) || parent == strings.Repeat("0", 16) || !lowerHex(flags, 2) {
		return "", "", false
	}
	return id, parent, true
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

// With is ctx carrying the trace id, with a fresh span id for this request;
// anything but a trace id is left out.
func With(ctx context.Context, id string) context.Context {
	if !lowerHex(id, 32) || id == strings.Repeat("0", 32) {
		return ctx
	}
	span := randomHex(8)
	for span == strings.Repeat("0", 16) {
		span = randomHex(8)
	}
	return context.WithValue(ctx, key{}, ids{trace: id, span: span})
}

// WithParent is With for a request whose traceparent was taken (Parent):
// its trace, a fresh span of its own, and the caller's span as its parent.
func WithParent(ctx context.Context, h string) (context.Context, bool) {
	id, parent, ok := parse(h)
	if !ok {
		return ctx, false
	}
	ctx = With(ctx, id)
	v := ctx.Value(key{}).(ids)
	v.parent = parent
	return context.WithValue(ctx, key{}, v), true
}

// Of is the trace id ctx carries, or "".
func Of(ctx context.Context) string {
	v, _ := ctx.Value(key{}).(ids)
	return v.trace
}

// Span is this request's own span id, or "".
func Span(ctx context.Context) string {
	v, _ := ctx.Value(key{}).(ids)
	return v.span
}

// Header is the traceparent for a call onward: this request's trace, with
// this request's span as the call's parent, sampled. "" with no trace.
func Header(ctx context.Context) string {
	v, _ := ctx.Value(key{}).(ids)
	if v.trace == "" {
		return ""
	}
	return "00-" + v.trace + "-" + v.span + "-01"
}

// Handler puts the context's trace and span, and the caller's span as parent
// when there was one, on every line logged with it.
type Handler struct{ Next slog.Handler }

func (h Handler) Enabled(ctx context.Context, l slog.Level) bool { return h.Next.Enabled(ctx, l) }

func (h Handler) Handle(ctx context.Context, r slog.Record) error {
	if v, _ := ctx.Value(key{}).(ids); v.trace != "" {
		r = r.Clone()
		r.AddAttrs(slog.String("trace", v.trace), slog.String("span", v.span))
		if v.parent != "" {
			r.AddAttrs(slog.String("parent", v.parent))
		}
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
