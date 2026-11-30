package planque

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
)

// KIFF's operators pause the hosted browser without a deploy: with
// PLANQUE_KIFF_SWITCHES on, a call refuses (browser_paused) and opens nothing
// while KIFF's hosted_browser switch reads off, and while the switches can't
// be read; it runs again once it reads on. A read stands switchEvery, so
// calls in between don't ask KIFF again. With the setting off, KIFF is never
// asked.
func TestKIFFsSwitchPausesTheHostedBrowser(t *testing.T) {
	e := newBrowserEnv(t)
	at := time.Now()
	e.s.Now = func() time.Time { return at }
	g := e.connect()
	open := func() string {
		_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
		return code(sc)
	}
	// Off: never read.
	if c := open(); c != "" || e.kiff.SwitchReads != 0 {
		t.Fatalf("without the setting: %q, %d reads", c, e.kiff.SwitchReads)
	}
	e.s.KIFFSwitches = true
	if c := open(); c != "" || e.kiff.SwitchReads != 1 {
		t.Fatalf("on: %q, %d reads", c, e.kiff.SwitchReads)
	}
	// Within switchEvery, no new read.
	e.kiff.SwitchesOff = map[string]bool{SwitchHostedBrowser: true}
	if c := open(); c != "" || e.kiff.SwitchReads != 1 {
		t.Fatalf("a read stands: %q, %d reads", c, e.kiff.SwitchReads)
	}
	sessions := e.b.Sessions
	at = at.Add(switchEvery)
	if c := open(); c != CodeBrowserPaused || e.kiff.SwitchReads != 2 || e.b.Sessions != sessions {
		t.Fatalf("switched off: %q, %d reads, %d → %d sessions", c, e.kiff.SwitchReads, sessions, e.b.Sessions)
	}
	// Another switch off doesn't pause it; the switches unread do.
	e.kiff.SwitchesOff = map[string]bool{"purchases": true}
	at = at.Add(switchEvery)
	if c := open(); c != "" {
		t.Fatalf("another switch off: %q", c)
	}
	e.kiff.SwitchesDown = true
	at = at.Add(switchEvery)
	if c := open(); c != CodeBrowserPaused {
		t.Fatalf("switches unread: %q", c)
	}
	// A failed read stands only switchRetry, not switchEvery: back on a second later.
	e.kiff.SwitchesDown = false
	at = at.Add(switchRetry)
	if c := open(); c != "" {
		t.Fatalf("read again a second later, on: %q", c)
	}
}

// A slow KIFF never holds a call past switchWait: the read gives up, counts
// the switches off, and the call is refused rather than kept waiting.
func TestASlowSwitchReadGivesUp(t *testing.T) {
	e := newBrowserEnv(t)
	e.s.KIFFSwitches = true
	g := e.connect()
	old := switchWait
	switchWait = 50 * time.Millisecond
	t.Cleanup(func() { switchWait = old })
	e.kiff.SwitchesSlow = 2 * time.Second
	started := time.Now()
	_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != CodeBrowserPaused || time.Since(started) > time.Second {
		t.Fatalf("a slow read: %q after %s", code(sc), time.Since(started))
	}
}

// KIFF's hosted_browser switch stops every way into a hosted session, not
// only an agent's calls: a sign-in view's start, a request on a view already
// open (which ends it, its session closed, nothing kept), a hand-over view's
// start, and the pay task's claim of a pay assignment. Each holds with the
// switch off and with the switches unread, and each runs again once it reads
// on.
func TestThePausedSwitchStopsEveryWayIntoTheHostedBrowser(t *testing.T) {
	for _, mode := range []string{"off", "unread"} {
		t.Run(mode, func(t *testing.T) {
			e, g := newHandEnv(t)
			ctx := context.Background()
			at := time.Now()
			e.s.Now = func() time.Time { return at }
			e.s.KIFFSwitches = true
			pause := func(paused bool) {
				e.kiff.SwitchesOff, e.kiff.SwitchesDown = nil, false
				if paused && mode == "off" {
					e.kiff.SwitchesOff = map[string]bool{SwitchHostedBrowser: true}
				} else if paused {
					e.kiff.SwitchesDown = true
				}
				at = at.Add(switchEvery)
			}

			// A sign-in view's start.
			pause(true)
			before := e.b.Sessions
			if st, out := e.startView(g.ID, nil); st != 503 || out["code"] != CodeBrowserPaused || e.b.Sessions != before {
				t.Fatalf("a view's start, paused: %d %v (sessions %d → %d)", st, out, before, e.b.Sessions)
			}
			pause(false)
			st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin})
			if st != 200 {
				t.Fatalf("a view's start, on: %d %v", st, out)
			}
			// A view already open: its next request ends it, nothing kept.
			pause(true)
			if st, _, body := e.view("POST", out["view"].(string)+"/frame", nil); st != 404 {
				t.Fatalf("a frame, paused: %d %s", st, body)
			}
			if open, _ := e.s.openSignIn(ctx, g); open != nil {
				t.Fatalf("the paused view is still open: %+v", open)
			}
			pause(false)
			if st, _, _ := e.view("POST", out["view"].(string)+"/input", map[string]any{"kind": "key", "key": "Enter"}); st != 404 {
				t.Fatalf("the ended view took input: %d", st)
			}

			// A hand-over view's start.
			_, sc := e.call(g, browseHand, map[string]any{"url": fakes.ShopLogin, "words": "Sign in here"})
			hand, _ := sc["hand"].(string)
			if hand == "" {
				t.Fatalf("the hand-over: %v", sc)
			}
			pause(true)
			if st, out := e.handView(g, hand, "view"); st != 503 || out["code"] != CodeBrowserPaused {
				t.Fatalf("a hand view, paused: %d %v", st, out)
			}
			pause(false)
			if st, out := e.handView(g, hand, "view"); st != 200 {
				t.Fatalf("a hand view, on: %d %v", st, out)
			}

			// The pay task's claim: not claimed while paused, so no task runs it.
			a := testAssignment()
			a.Lease.Tenant = tenant
			id, err := e.s.mintAssignment(ctx, g.ID, a)
			if err != nil {
				t.Fatal(err)
			}
			pause(true)
			if _, _, err := e.s.claimAssignment(ctx, id, "task-1"); !errors.Is(err, errHostedPaused) {
				t.Fatalf("a claim, paused: %v", err)
			}
			pause(false)
			if _, token, err := e.s.claimAssignment(ctx, id, "task-1"); err != nil || token == "" {
				t.Fatalf("a claim, on: %v", err)
			}
		})
	}
}
