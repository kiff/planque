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

// Where the Card asks at each step the click has its yes first. The request
// that its page then sends wasn't shown to anybody, so it doesn't go on that
// yes: it's said once as what it is, and goes on a yes of its own.
func TestAYesToAClickIsNotOneToWhatItsScriptSends(t *testing.T) {
	e, g := ownCart(t)
	start := time.Now()
	_, sc := e.callAt(g, "run_a", start, browseOpen, map[string]any{"url": fakes.ShopItem})
	args := e.addToCart()
	args["read"] = sc["read"]
	out, sc := e.callOn(g, "run_a", "exc_click", start, browseAct, args)
	if code(sc) != browser.CodeHeldSend || sc["state"] != "waits" || sc["form"] == nil || len(e.b.Arrived) != 0 {
		t.Fatalf("the yes to the click let it go, or it wasn't said: %s %v, arrived %q", out, sc, e.b.Arrived)
	}
	args["steps"].([]map[string]any)[0]["form"] = sc["form"]
	out, sc = e.yes(g, start.Add(time.Minute), args)
	if code(sc) != "" || len(e.b.Arrived) != 1 || e.b.Arrived[0] != ownArrived {
		t.Fatalf("it didn't go on its own yes: %s %v, arrived %q", out, sc, e.b.Arrived)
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

// A page whose script sends the very form that the step said: it goes in the
// same call, with no second question, where its quantity is the one that was
// read before the yes, and in no other case.
func TestAScriptThatSendsTheFormAsShownGoesOnTheOneYes(t *testing.T) {
	const item, cart = "https://shop.example/pen", "https://shop.example/cart"
	mark := func() *browser.FormMark {
		return &browser.FormMark{Method: "post", Action: cart, Enctype: "application/x-www-form-urlencoded", Fields: map[string]int{"qty": 1}}
	}
	other := mark()
	other.Fields["note"] = 1
	for name, c := range map[string]struct {
		qty      string
		sent     *browser.FormMark
		approval string
		goes     bool
	}{
		"as it was shown":                       {"2", mark(), "exc_cart", true},
		"another quantity than was shown":       {"20", mark(), "exc_cart", false},
		"a field more than was shown":           {"2", other, "exc_cart", false},
		"by the Card alone, on its form's mark": {"20", mark(), "", true},
		"an older browser that says no mark":    {"2", nil, "exc_cart", false},
	} {
		t.Run(name, func(t *testing.T) {
			e, g := newHandEnv(t)
			e.b.Pages = map[string]browser.Page{item: {URL: item, Title: "A pen",
				Fields:   []browser.Field{{Ref: "f1", Label: "Quantity", Value: "1"}},
				Controls: []browser.Control{{Ref: "c1", Label: "Add to cart", Submits: true, Form: mark()}}},
				cart: {URL: cart, Title: "Your cart"}}
			e.b.Holds = map[string]*fakes.HeldRequest{"c1": {Method: "POST", Origin: "https://shop.example", Path: "/cart", Body: "qty=" + c.qty,
				Fields: []browser.HeldField{{Name: "qty", Value: c.qty}}, After: cart, Mark: c.sent}}
			out, sc := e.call(g, browseOpen, map[string]any{"url": item})
			if code(sc) != "" {
				t.Fatalf("open: %s", out)
			}
			out, sc = e.callOn(g, "run_a", c.approval, time.Now(), browseAct, map[string]any{"url": item, "read": sc["read"],
				"steps": []map[string]any{{"fill": "f1", "value": "2", "label": "Quantity"},
					{"click": "c1", "label": "Add to cart", "submits": true, "form": formOf(sc["page"].(map[string]any), "c1")}}})
			if went := len(e.b.Arrived) == 1; went != c.goes || c.goes != (code(sc) == "") {
				t.Fatalf("%s %v, arrived %q", out, sc, e.b.Arrived)
			}
		})
	}
}
