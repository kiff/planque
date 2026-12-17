package planque

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// A build planque doesn't list is refused (403), and what it said of itself
// is logged: its manifest hash, version and system, so a store release's
// installed hash (the store's changes to the manifest make it differ from the
// zip's, and it may differ by system) is read from the log to allowlist it.
// Only in their shapes: anything else is logged as "malformed". Never the key
// or the proof.
func TestARefusedChromeBuildLogsWhatItSaidOfItself(t *testing.T) {
	e := chromeEnv(t)
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	base, n := time.Now(), 0
	e.phone.Now = func() time.Time { n++; return base.Add(time.Duration(n) * time.Second) }
	post := func(hash, version, os string) int {
		st, out := e.do("POST", "/v1/accounts/"+tenant+"/chromes/pairings", map[string]any{}, e.phone, "")
		if st != 201 {
			t.Fatalf("open: %d %v", st, out)
		}
		key, _ := p256Key(t)
		st, _ = e.do("POST", "/v1/extension/pairings/"+out["lookup"].(string), map[string]any{"key": key, "version": version,
			"manifest_hash": hash, "browser": "Chrome 131", "os": os, "proof": b64(32)}, nil, "")
		return st
	}
	installed := strings.Repeat("8f", 32)
	if st := post(installed, "0.2.24", "macOS 15.1"); st != 403 {
		t.Fatalf("an unlisted build: %d, want 403", st)
	}
	line := logs.String()
	for _, want := range []string{`msg="chrome build not listed"`, "manifest_hash=" + installed, "version=0.2.24", `os="macOS 15.1"`} {
		if !strings.Contains(line, want) {
			t.Errorf("the log lacks %s:\n%s", want, line)
		}
	}
	if strings.Contains(line, "proof") || strings.Contains(line, "key=") {
		t.Errorf("the log carries the key or proof:\n%s", line)
	}
	// What isn't in its shape is logged as malformed, never as sent.
	logs.Reset()
	if st := post("<script>"+strings.Repeat("a", 60), "0.2.24\nINFO forged", "macOS\x00"); st != 403 && st != 400 {
		t.Fatalf("a malformed build: %d", st)
	}
	// Each request's own line aside, one line at most: a value's newline never
	// starts a line of its own.
	var kept []string
	for _, l := range strings.SplitAfter(logs.String(), "\n") {
		// The request's own line, and the readiness count of a routine call
		// signed with no window (the pairing's open), are set aside.
		if !strings.Contains(l, " msg=request ") && !strings.Contains(l, `msg="routine call without a window"`) {
			kept = append(kept, l)
		}
	}
	if out := strings.Join(kept, ""); out != "" && (strings.Contains(out, "<script>") || strings.Contains(out, "forged") || strings.Count(out, "\n") > 1) {
		t.Errorf("a malformed value reached the log as sent:\n%s", out)
	}
}
