package planque

import (
	"bytes"
	"context"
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
		name                        string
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

// A step's held send named no hold, and the session's open hold is another
// method or another origin than the one the step names: nothing is handed,
// and the step reads held, nothing sent.
// Plant: the method and origin check out of heldFromSession hands it.
func TestAnOpenHoldOfAnotherSendIsNeverHandedForTheStep(t *testing.T) {
	for _, c := range []struct{ name, method, origin string }{
		{"another method", "PUT", ""},
		{"another origin", "", "https://elsewhere.example"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, g := sendEnv(t)
			var logs bytes.Buffer
			e.s.Logger = slog.New(slog.NewTextHandler(&logs, nil))
			e.b.HoldUnsaid, e.b.HoldUnsaidMethod, e.b.HoldUnsaidOrigin = true, c.method, c.origin
			out, sc := e.actSend(g)
			if code(sc) != browser.CodeHeldSend || sc["hand"] != nil || sc["state"] == "handed" || sc["sent"] != false {
				t.Fatalf("a hold of another send was handed for the step: %s %v", out, sc)
			}
			if !strings.Contains(logs.String(), "a held send wasn't handed over: the worker named no hold") {
				t.Fatalf("not handed, and not said why:\n%s", logs.String())
			}
		})
	}
}

// heldStub is a session whose open hold is view: only Held is read.
type heldStub struct {
	browser.Session
	view browser.HeldView
}

func (h heldStub) Held(context.Context) (browser.HeldView, error) { return h.view, nil }
func (h heldStub) Release(context.Context, string, string) (browser.Page, error) {
	return browser.Page{}, nil
}
func (h heldStub) Drop(context.Context, string) error { return nil }

// An open hold older than the step (a run's session outlives its call), or
// one the worker names without its id or its digest, is never taken for the
// step's; one made during it, within the clocks' skew, is. Plants: the
// hold's time not checked adopts the older one; the id or digest check out
// adopts a hold without it.
func TestOnlyAHoldMadeDuringTheStepIsTakenForIt(t *testing.T) {
	e := newBrowserEnv(t)
	g := &Grant{ID: "grt_test"}
	step := time.Now()
	for _, c := range []struct {
		name  string
		held  time.Time
		taken bool
	}{
		{"made during the step", step.Add(time.Second), true},
		{"within the skew", step.Add(-heldClockSkew / 2), true},
		{"older than the step", step.Add(-time.Minute), false},
		{"no digest", step, false},
		{"no hold id", step, false},
	} {
		held := &browser.HeldSendError{Method: "POST", Origin: "https://api.shop.example"}
		view := browser.HeldView{Hold: "hs_1", Digest: "d1", Method: "POST", Origin: "https://api.shop.example", Held: c.held}
		switch c.name {
		case "no digest":
			view.Digest = ""
		case "no hold id":
			view.Hold = ""
		}
		sess := heldStub{view: view}
		e.s.heldFromSession(context.Background(), g, sess, held, step)
		if got := held.Hold != "" || held.Digest != ""; got != c.taken {
			t.Errorf("%s: taken %v, want %v", c.name, got, c.taken)
		}
	}
}
