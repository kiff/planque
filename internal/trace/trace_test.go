package trace

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"testing"
)

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

// A parent's trace id is taken only from a well-formed W3C traceparent; any
// other header starts a fresh trace rather than carrying the caller's text.
func TestParentIsReadOnlyFromAWellFormedTraceparent(t *testing.T) {
	good := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	if id, ok := Parent(good); !ok || id != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("Parent(%q) = %q, %v", good, id, ok)
	}
	// Version 00 only (work design/what-may-be-logged.md §3): a later
	// version's header starts a fresh trace, whatever its fields.
	if id, ok := Parent("01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-later"); ok {
		t.Fatalf("a later version was taken: %q", id)
	}
	if got := ParentSpan(good); got != "00f067aa0ba902b7" {
		t.Fatalf("ParentSpan(%q) = %q", good, got)
	}
	for _, bad := range []string{
		"",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7",         // no flags
		"00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01",      // upper case
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01",      // all-zero trace id
		"00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",      // all-zero parent id
		"ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",      // version ff
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-more", // version 00 has four fields
		"00-4bf92f3577b34da6a3ce929d0e0e473-00f067aa0ba902b7-01",       // short trace id
		"00-ben@example.com0000000000000000-00f067aa0ba902b7-01",       // text, not hex
		" 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",     // a leading space
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-0g",      // flags not hex
	} {
		if id, ok := Parent(bad); ok {
			t.Errorf("Parent(%q) = %q, want refused", bad, id)
		}
	}
}

// A fresh trace id is 32 lower-case hex characters, never all zeros, and two
// are never the same.
func TestNewIsARandomTraceID(t *testing.T) {
	a, b := New(), New()
	if !hex32.MatchString(a) || !hex32.MatchString(b) || a == b || a == strings.Repeat("0", 32) {
		t.Fatalf("New() = %q, %q", a, b)
	}
}

// The header sent onward names the request's trace, with this request's own
// span as its parent, so the next service's lines join this one's and name
// where they came from; with no trace, none is sent.
func TestHeaderCarriesTheTraceOnward(t *testing.T) {
	ctx := With(context.Background(), "4bf92f3577b34da6a3ce929d0e0e4736")
	h := Header(ctx)
	if id, ok := Parent(h); !ok || id != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("Header = %q: not this trace", h)
	}
	span := Span(ctx)
	if len(span) != 16 || span == strings.Repeat("0", 16) || h != "00-4bf92f3577b34da6a3ce929d0e0e4736-"+span+"-01" {
		t.Fatalf("Header = %q: not this request's span %q as the parent", h, span)
	}
	if Span(With(context.Background(), "4bf92f3577b34da6a3ce929d0e0e4736")) == span {
		t.Fatal("each request is its own span")
	}
	if Header(context.Background()) != "" {
		t.Fatal("no trace, no header")
	}
	if Of(With(context.Background(), "not a trace id")) != "" {
		t.Fatal("only a trace id is kept")
	}
}

// Every line logged with the request's context carries its trace; a line
// with no trace carries none.
func TestHandlerPutsTheTraceOnEveryLine(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(Handler{Next: slog.NewJSONHandler(&buf, nil)})
	ctx := With(context.Background(), "4bf92f3577b34da6a3ce929d0e0e4736")
	log.InfoContext(ctx, "request", slog.String("route", "GET /healthz"))
	log.With(slog.String("part", "kiff")).WarnContext(ctx, "held")
	log.Info("no context")
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines: %q", lines)
	}
	for i, want := range []string{"4bf92f3577b34da6a3ce929d0e0e4736", "4bf92f3577b34da6a3ce929d0e0e4736", ""} {
		var m map[string]any
		if err := json.Unmarshal([]byte(lines[i]), &m); err != nil {
			t.Fatal(err)
		}
		got, _ := m["trace"].(string)
		if got != want {
			t.Errorf("line %d trace = %q, want %q (%s)", i, got, want, lines[i])
		}
	}
}
