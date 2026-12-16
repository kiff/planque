package planque

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// A run's act whose send is held, on the session the run's open kept, is
// handed to the person as on a fresh session: the hand-over is kept and
// the act answers "handed". So is one whose worker kept the send but
// answered the step without the hold's id and digest (its step ended as
// the hold was being decided): planque reads the session's open hold,
// the same method to the same origin, and hands that.
// Plant: the open hold not read (heldFromSession out) leaves the
// "unsaid" cases unhanded, as try 6's act was.
func TestARunsHeldSendOnItsKeptSessionIsHanded(t *testing.T) {
	for _, c := range []struct {
		name                         string
		holds, setter, warm, unsaid bool
	}{
		{"plain", false, false, false, false},
		{"credit holds", true, false, false, false},
		{"pool setter", false, true, false, false},
		{"warm", false, false, true, false},
		{"all", true, true, true, false},
		{"unsaid", false, false, false, true},
		{"unsaid, all", true, true, true, true},
	} {
		t.Run(c.name, func(t *testing.T) { runHeldSend(t, c.holds, c.setter, c.warm, c.unsaid) })
	}
}

func runHeldSend(t *testing.T, holds, setter, warm, unsaid bool) {
	e, g := sendEnv(t)
	e.s.BrowserWarm = warm
	e.b.HoldUnsaid = unsaid
	if holds {
		e.s.BrowserHolds = true
		e.kiff.BrowserCredits = map[string]int64{tenant: 1000}
	}
	if setter {
		e.s.BrowserSetter = &fakeSetter{}
	}
	var logs bytes.Buffer
	e.s.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	opened := time.Now()
	if out, sc := e.callAt(g, "run_a", opened, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("the open: %s", out)
	}
	out, sc := e.callAt(g, "run_a", opened.Add(90*time.Second), browseAct, map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem),
		"steps": []map[string]any{{"click": "add", "label": "Add to cart", "submits": true}}})
	hand, _ := sc["hand"].(string)
	if e.b.Sessions != 1 {
		t.Fatalf("the act started its own session: %d", e.b.Sessions)
	}
	if code(sc) != browser.CodeHeldSend || sc["state"] != "handed" || !strings.HasPrefix(hand, "hh_") {
		t.Fatalf("the run's held send wasn't handed: %s %v\nlogs:\n%s", out, sc, logs.String())
	}
}
