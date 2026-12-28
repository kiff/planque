package planque

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// What a page's own script sends (own_send.go), planque's half: told with its
// mark, sent once by the same call that names it, and never as another
// request. The worker's half is in internal/browserworker/ownsend_test.go.

// ownCart is the hand env with an "Add to cart" that the page's script sends:
// every value of it accounted for.
func ownCart(t *testing.T) (*browserEnv, *Grant) {
	t.Helper()
	e, g := sendEnv(t)
	e.b.Holds["add"] = &fakes.HeldRequest{Method: "POST", Origin: "https://api.shop.example", Path: "/cart", Body: "id=7&qty=2",
		After: fakes.ShopCart, Mark: &browser.FormMark{Method: "post", Action: "https://api.shop.example/cart",
			Enctype: "application/x-www-form-urlencoded", Fields: map[string]int{"id": 1, "qty": 1}}}
	return e, g
}

// told is the taf's click, held and told: the call that sends it.
func (e *browserEnv) told(g *Grant, at time.Time) map[string]any {
	e.t.Helper()
	_, sc := e.callAt(g, "run_a", at, browseOpen, map[string]any{"url": fakes.ShopItem})
	again := e.addToCart()
	again["read"] = sc["read"]
	out, sc := e.callAt(g, "run_a", at, browseAct, again)
	if code(sc) != browser.CodeHeldSend || sc["state"] != "waits" || sc["form"] == nil || sc["hand"] != nil || sc["sent"] != false {
		e.t.Fatalf("the script's request wasn't told: %s %v", out, sc)
	}
	if len(e.b.Arrived) != 0 {
		e.t.Fatalf("it went before anything was decided: %q", e.b.Arrived)
	}
	again["steps"].([]map[string]any)[0]["form"] = sc["form"]
	return again
}

// yes is the call on its person's yes, given at at.
func (e *browserEnv) yes(g *Grant, at time.Time, args map[string]any) (string, map[string]any) {
	e.t.Helper()
	defer e.clock(func() time.Time { return at })()
	e.b.Clock = func() time.Time { return at }
	return e.callOn(g, "run_a", "exc_cart", at, browseAct, args)
}

const ownArrived = "POST https://api.shop.example /cart id=7&qty=2"

// The same call with the mark sends that request, once, with nothing opened or
// clicked again; made a second time it sends nothing.
func TestAScriptsRequestGoesOnceByTheCallThatNamesIt(t *testing.T) {
	e, g := ownCart(t)
	start := time.Now()
	again := e.told(g, start)
	steps := len(e.b.Steps)
	out, sc := e.yes(g, start.Add(8*time.Minute), again)
	if code(sc) != "" || len(e.b.Arrived) != 1 || e.b.Arrived[0] != ownArrived {
		t.Fatalf("it didn't go: %s %v, arrived %q", out, sc, e.b.Arrived)
	}
	if e.b.Sessions != 1 || len(e.b.Steps) != steps {
		t.Errorf("%d sessions, and %d clicks after the first", e.b.Sessions, len(e.b.Steps)-steps)
	}
	if n, _ := sc["steps_run"].(float64); n != 1 {
		t.Errorf("steps_run: %v", sc["steps_run"])
	}
	e.yes(g, start.Add(9*time.Minute), again)
	if len(e.b.Arrived) != 1 {
		t.Errorf("the same call sent it again: %q", e.b.Arrived)
	}
}

// A yes after the session's end reads the page anew: the very same request
// goes, and another one doesn't, with no second question.
func TestALateYesSendsTheSameRequestOrNothing(t *testing.T) {
	for name, body := range map[string]string{"the same": "id=7&qty=2", "another quantity": "id=7&qty=20"} {
		t.Run(name, func(t *testing.T) {
			e, g := ownCart(t)
			start := time.Now()
			again := e.told(g, start)
			e.b.Holds["add"].Body = body
			out, sc := e.yes(g, start.Add(3*time.Hour), again)
			if body == "id=7&qty=2" {
				if code(sc) != "" || len(e.b.Arrived) != 1 || e.b.Arrived[0] != ownArrived {
					t.Fatalf("it didn't go: %s %v, arrived %q", out, sc, e.b.Arrived)
				}
				return
			}
			if out != "Nothing was sent: the page changed since you said yes." || sc["state"] != nil || sc["hand"] != nil || len(e.b.Arrived) != 0 {
				t.Fatalf("%s %v, arrived %q", out, sc, e.b.Arrived)
			}
		})
	}
}

// Where a value isn't known, or the worker says nothing of the request, it's
// its person's to see and send, as before; so is one of a call in no run.
func TestAScriptsRequestWithNoWholeMarkIsHandedOver(t *testing.T) {
	for name, c := range map[string]struct {
		mark *browser.FormMark
		run  string
	}{
		"its site alone":  {&browser.FormMark{Host: "https://api.shop.example"}, "run_a"},
		"an older worker": {nil, "run_a"},
		"no run": {&browser.FormMark{Method: "post", Action: "https://api.shop.example/cart",
			Enctype: "application/x-www-form-urlencoded", Fields: map[string]int{"id": 1}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e, g := ownCart(t)
			e.b.Holds["add"].Mark = c.mark
			out, sc := e.callAt(g, c.run, time.Now(), browseAct, e.addToCart())
			if code(sc) != browser.CodeHeldSend || sc["state"] != "handed" || sc["form"] != nil || len(e.b.Arrived) != 0 {
				t.Fatalf("%s %v, arrived %q", out, sc, e.b.Arrived)
			}
		})
	}
}

// A mark that no call was told of names nothing: it's the page's form's, and
// this page has none like it.
func TestAMarkThatNobodyWasToldSendsNothing(t *testing.T) {
	e, g := ownCart(t)
	args := e.addToCart()
	args["steps"].([]map[string]any)[0]["form"] = e.b.Holds["add"].Mark
	out, sc := e.yes(g, time.Now(), args)
	if code(sc) == "" || len(e.b.Arrived) != 0 {
		t.Fatalf("%s %v, arrived %q", out, sc, e.b.Arrived)
	}
}

// Of two calls that both read what they may send, one sends it.
func TestOneOfTwoCallsMaySendAScriptsRequest(t *testing.T) {
	e, g := ownCart(t)
	again := e.told(g, time.Now())
	var a browserArgs
	if err := json.Unmarshal(mustJSON(again), &a); err != nil {
		t.Fatal(err)
	}
	if err := e.s.readOwnSend(context.Background(), g, &a); err != nil || a.own == nil {
		t.Fatalf("what the call names wasn't found: %v", err)
	}
	if first, second := e.s.claimOwnSend(context.Background(), g, a), e.s.claimOwnSend(context.Background(), g, a); !first || second {
		t.Fatalf("the first may send it: %v; the second: %v", first, second)
	}
}
