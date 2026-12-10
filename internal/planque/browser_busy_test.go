package planque

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// A hosted worker that refuses a start as busy (each task serves one
// session; the next is a fresh task that first keeps a site's spacing) is a
// wait: the call is answered browser_busy, sent false, with retry_after the
// fresh task's wait, which a taf waits out; never browser_unavailable. The
// sign-in view says the same to the phone. A worker that can't start a
// browser at all is still down.
func TestABusyWorkerIsAWaitNotABrowserDown(t *testing.T) {
	e := newBrowserEnv(t)
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	g := e.connect()
	wait := int(workerBusyWait.Seconds())
	if wait != 60 {
		t.Fatalf("the wait is the fresh task's spacing, a minute: %d", wait)
	}

	busy := func(what string, out string, sc map[string]any) {
		t.Helper()
		if code(sc) != browser.CodeBrowserBusy || sc["sent"] != false || sc["retry_after"] != float64(wait) || sc["refused_by"] != "connection" {
			t.Fatalf("%s on a busy worker: %s %v", what, out, sc)
		}
		if !strings.Contains(out, "try again in about 60 seconds") || !strings.Contains(out, "Nothing was sent") {
			t.Fatalf("%s's words: %s", what, out)
		}
	}

	// A read first, so the pay has its described checkout.
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); sc["total"] != "2.50" {
		t.Fatalf("read: %v", sc)
	}
	read := e.b.ReadOf(fakes.ShopItem)
	started := e.b.Sessions
	e.b.Busy = true
	out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	busy("an open", out, sc)
	out, sc = e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": read, "steps": []map[string]any{{"click": "add", "label": "Add to cart", "submits": true}}})
	busy("an act", out, sc)
	out, sc = e.call(g, "browse_pay", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
	busy("a pay", out, sc)
	if e.b.Sessions != started || len(e.b.Orders) != 0 {
		t.Fatalf("a busy worker started a session or placed an order: %d %v", e.b.Sessions, e.b.Orders)
	}
	line := logs.String()
	if !strings.Contains(line, `"msg":"browser busy"`) || !strings.Contains(line, `"retry_after":60`) || strings.Contains(line, `"msg":"browser unavailable"`) {
		t.Fatalf("the log: %s", line)
	}

	// Down is still down.
	e.b.Busy, e.b.Down = false, true
	out, sc = e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != browser.CodeBrowserDown || sc["retry_after"] != nil {
		t.Fatalf("a down worker: %s %v", out, sc)
	}
	e.b.Busy, e.b.Down = true, false

	// The phone's sign-in view: 409, the same code and wait, and the lease
	// given back, so the next ask isn't refused as the account's own busy.
	st, view := e.startView(g.ID, nil)
	if st != 409 || view["code"] != browser.CodeBrowserBusy || view["retry_after"] != float64(wait) || !strings.Contains(view["words"].(string), "about 60 seconds") {
		t.Fatalf("a sign-in view on a busy worker: %d %v", st, view)
	}
	e.b.Busy = false
	if st, view := e.startView(g.ID, map[string]any{"url": fakes.ShopItem}); st != 200 {
		t.Fatalf("the view once the worker is free: %d %v", st, view)
	}
}

// The hand-over's start on a busy worker is the same wait, and the account's
// browser is given back: once the worker is free the hand-over is taken.
func TestABusyWorkerAtTheHandOverIsAWait(t *testing.T) {
	e, g := newHandEnv(t)
	e.b.Busy = true
	started := e.b.Sessions
	out, sc := e.call(g, browseHand, map[string]any{"url": fakes.ShopLogin, "words": "Sign in here, then tap Done"})
	if code(sc) != browser.CodeBrowserBusy || sc["sent"] != false || sc["retry_after"] != float64(workerBusyWait.Seconds()) || !strings.Contains(out, "try again in about 60 seconds") {
		t.Fatalf("a hand-over on a busy worker: %s %v", out, sc)
	}
	if e.b.Sessions != started {
		t.Fatalf("a busy worker started a session: %d → %d", started, e.b.Sessions)
	}
	e.b.Busy = false
	if out, sc := e.call(g, browseHand, map[string]any{"url": fakes.ShopLogin, "words": "Sign in here, then tap Done"}); code(sc) != "" {
		t.Fatalf("the hand-over once the worker is free: %s %v", out, sc)
	}
}
