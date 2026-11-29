package planque

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// A browser that can't start is said once in the log, with the worker's
// words, and when the worker is older than planque the refusal says it needs
// redeploying; /healthz says the worker's state for planque's deploy.
func TestABrowserThatCantStartIsSaidAndAnOlderWorkerNamed(t *testing.T) {
	e := newBrowserEnv(t)
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	g := e.connect()

	if st, out := e.healthz(); st != 200 || out["browser"] != workerCurrent {
		t.Fatalf("healthz with a current worker: %d %v", st, out)
	}

	e.b.Down, e.b.OldContract = true, true
	e.s.worker = workerCheck{} // a new process: nothing checked yet
	out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != browser.CodeBrowserDown || !strings.Contains(out, "the browser couldn't be started: the browser worker is down") || !strings.Contains(out, "needs redeploying") {
		t.Fatalf("an older worker's refusal: %s", out)
	}
	line := logs.String()
	if !strings.Contains(line, `"msg":"browser unavailable"`) || !strings.Contains(line, `"worker":"older"`) || !strings.Contains(line, `"grant":"`+g.ID+`"`) || !strings.Contains(line, `"tool":"browse_open"`) {
		t.Fatalf("the log line: %s", line)
	}
	if _, out := e.healthz(); out["browser"] != workerOlder {
		t.Fatalf("healthz with an older worker: %v", out)
	}

	// A worker that doesn't answer: unreachable, and the words don't blame
	// its age.
	e.b.OldContract = false
	e.s.worker = workerCheck{}
	if out, _ := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); strings.Contains(out, "needs redeploying") {
		t.Fatalf("a down worker blamed on its age: %s", out)
	}
	if _, out := e.healthz(); out["browser"] != workerUnreachable {
		t.Fatalf("healthz with a worker down: %v", out)
	}
}

// With no worker configured, /healthz says nothing about a browser.
func TestHealthzWithNoWorkerSaysNoBrowser(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.Browser = nil
	if st, out := e.healthz(); st != 200 || out["ok"] != true || out["browser"] != nil {
		t.Fatalf("healthz: %d %v", st, out)
	}
}

func (e *browserEnv) healthz() (int, map[string]any) {
	e.t.Helper()
	res, err := e.client.Get(e.url + "/healthz")
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}
