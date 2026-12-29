package planque

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// A step whose page tried to send, held by the worker's send fence, stops the
// steps there: the taf is told what was held by its method and origin only,
// that the steps before it ran, and that nothing of the held one was sent.
// A step that may have sent something ends unknown.
func TestAHeldSendStopsTheStepsAndSaysWhatWasHeld(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	e.b.HoldSends = map[string]*browser.HeldSendError{"add": {Method: "POST", Origin: "https://shop.example"}}
	steps := []map[string]any{{"fill": "qty", "value": "2", "label": "Quantity"}, {"click": "add", "label": "Add to cart", "submits": true}}
	out, sc := e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": steps})
	held, _ := sc["held"].(map[string]any)
	if code(sc) != browser.CodeHeldSend || sc["steps_run"] != float64(1) || sc["sent"] != true || held["method"] != "POST" || held["origin"] != "https://shop.example" {
		t.Fatalf("a held second step: %s %v", out, sc)
	}
	if !strings.Contains(out, "step 2") || !strings.Contains(out, "POST to https://shop.example") || !strings.Contains(out, "The steps before it ran") || strings.Contains(out, "Add to cart") {
		t.Fatalf("its words: %s", out)
	}
	// Held at the first step: nothing ran, nothing was sent.
	out, sc = e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": steps[1:]})
	if code(sc) != browser.CodeHeldSend || sc["steps_run"] != float64(0) || sc["sent"] != false || !strings.Contains(out, "Nothing was sent") {
		t.Fatalf("a held first step: %s %v", out, sc)
	}
	// A step that may have sent (a reviewed send went beside the held one,
	// or it opened a socket) isn't one that sent nothing: its end isn't
	// known. Each in a run of its own: in the same run, the step an unknown
	// end marked isn't run again (act_unsure.go).
	for i, h := range []*browser.HeldSendError{{Method: "POST", Origin: "https://shop.example", Passed: true}, {Method: "WEBSOCKET", Origin: "wss://shop.example"}} {
		e.run = fmt.Sprintf("run_fence_%d", i)
		e.b.HoldSends = map[string]*browser.HeldSendError{"add": h}
		out, sc = e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": steps[1:]})
		if code(sc) == browser.CodeHeldSend || !strings.Contains(out, "isn't known") || strings.Contains(out, "Nothing was sent") {
			t.Fatalf("a step that may have sent (%+v): %s %v", h, out, sc)
		}
		// Its form went: said so, with what was stopped after it.
		if went := strings.Contains(out, "Step 1 sent its form, as approved") && strings.Contains(out, "POST to https://shop.example"); went != h.Passed {
			t.Fatalf("whether its form went (%+v): %s", h, out)
		}
	}
}

// A pay whose click was held sent nothing, so no order exists and its
// checkout isn't marked unknown: once read again, a pay goes through once. A
// WebSocket opened by the click isn't a held send: what it carried isn't
// known, so the pay ends unknown, as a lost answer does.
// Category: money
// Attack: a place-order click's send is held, and the checkout is left blocked as unknown, or told it was placed
// Refused: held_send, no order, the checkout payable again after a new read; a socket ends unknown
func TestAHeldPayClickPlacesNoOrderAndLeavesTheCheckoutPayable(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	read := func() {
		t.Helper()
		if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); sc["total"] != "2.50" {
			t.Fatalf("read: %v", sc)
		}
	}
	read()
	e.b.HoldSends = map[string]*browser.HeldSendError{"place": {Method: "POST", Origin: "https://shop.example"}}
	out, sc := e.call(g, "browse_pay", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
	if code(sc) != browser.CodeHeldSend || sc["sent"] != false || len(e.b.Orders) != 0 || !strings.Contains(out, "no order was placed") {
		t.Fatalf("a held pay click: %s %v (orders %v)", out, sc, e.b.Orders)
	}
	// Its read was used: a pay needs a new one, and isn't refused as unknown.
	if _, sc := e.call(g, "browse_pay", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != browser.CodeTotalUnread {
		t.Fatalf("a pay with no new read: %v", sc)
	}
	e.b.HoldSends = nil
	read()
	if out, sc := e.call(g, "browse_pay", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); code(sc) != "" || len(e.b.Orders) != 1 {
		t.Fatalf("the pay after a new read: %s (orders %v)", out, e.b.Orders)
	}
	// A socket the click opened: unknown, and the checkout is marked.
	e.b.Total = "9.00"
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); sc["total"] != "9.00" {
		t.Fatalf("a new cart's read: %v", sc)
	}
	e.b.HoldSends = map[string]*browser.HeldSendError{"place": {Method: "WEBSOCKET", Origin: "wss://shop.example"}}
	if out, _ := e.call(g, "browse_pay", map[string]any{"url": fakes.ShopCheckout, "ref": "place"}); !strings.Contains(out, "isn't known") {
		t.Fatalf("a pay click that opened a socket: %s", out)
	}
	e.b.HoldSends = nil
	if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); sc["total"] != nil {
		t.Fatalf("the socket's checkout read as payable: %v", sc)
	}
}

// A worker older than the fence (browser.FenceContract) runs every click
// unfenced, with no sign: no step and no pay's click runs on it. The act is
// refused with its fixed code before anything runs, and nothing was sent.
// Reads still open pages there.
func TestNoStepRunsOnAWorkerThatWouldntHoldItsSends(t *testing.T) {
	for _, old := range []struct {
		name string
		set  func(b *fakes.Browser)
	}{
		{"a worker of the contract before the fence", func(b *fakes.Browser) { b.Contract = browser.FenceContract - 1 }},
		{"a worker older than planque", func(b *fakes.Browser) { b.OldContract = true }},
	} {
		t.Run(old.name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			old.set(e.b)
			steps := []map[string]any{{"fill": "qty", "value": "2", "label": "Quantity"}, {"click": "add", "label": "Add to cart", "submits": true}}
			out, sc := e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": steps})
			if code(sc) != browser.CodeUnfenced || sc["sent"] != false || len(e.b.Steps) != 0 {
				t.Fatalf("a step on it: %s %v (steps run %v)", out, sc, e.b.Steps)
			}
			if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); sc["total"] != "2.50" {
				t.Fatalf("a read on it: %v", sc)
			}
			out, sc = e.call(g, "browse_pay", map[string]any{"url": fakes.ShopCheckout, "ref": "place"})
			if code(sc) != browser.CodeUnfenced || sc["sent"] != false || len(e.b.Orders) != 0 || len(e.b.Steps) != 0 {
				t.Fatalf("a pay on it: %s %v (orders %v)", out, sc, e.b.Orders)
			}
		})
	}
	// Today's worker runs them.
	e := newBrowserEnv(t)
	g := e.connect()
	steps := []map[string]any{{"fill": "qty", "value": "2", "label": "Quantity"}}
	if out, sc := e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": steps}); code(sc) != "" || len(e.b.Steps) != 1 {
		t.Fatalf("a step on today's worker: %s %v", out, sc)
	}
}
