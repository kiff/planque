package planque

import (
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
	e.kiff.SwitchesDown = false
	at = at.Add(switchEvery)
	if c := open(); c != "" {
		t.Fatalf("read again, on: %q", c)
	}
}
