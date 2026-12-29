package planque

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// What a page's own script sends (own_send.go), planque's half: told with its
// mark, sent once by the same call that names it, and never as another
// request. The worker's half is in internal/browserworker/ownsend_test.go.

// ownCart is the hand env with an "Add to cart" that the page's script sends:
// every value of it accounted for, the quantity as the page shows it.
func ownCart(t *testing.T) (*browserEnv, *Grant) {
	t.Helper()
	e, g := sendEnv(t)
	e.b.Holds["add"] = &fakes.HeldRequest{Method: "POST", Origin: "https://api.shop.example", Path: "/cart", Body: "id=70417&qty=1",
		Fields: []browser.HeldField{{Name: "id", Value: "70417"}, {Name: "qty", Value: "1"}},
		After:  fakes.ShopCart, Mark: &browser.FormMark{Method: "post", Action: "https://api.shop.example/cart",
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
	if next, _ := sc["next"].(string); next == "" || !strings.Contains(out, next) {
		e.t.Fatalf("the text doesn't say what the taf does next: %s", out)
	}
	again["steps"].([]map[string]any)[0]["form"] = givenBack(e.t, out)["form"]
	return again
}

// givenBack is what a refusal's text hands the taf for its next call, read from
// the text alone, as a taf gets it.
func givenBack(t *testing.T, text string) map[string]any {
	t.Helper()
	for line := range strings.Lines(text) {
		var out map[string]any
		if json.Unmarshal([]byte(line), &out) == nil && len(out) == 1 {
			return out
		}
	}
	t.Fatalf("the text hands the taf nothing for its next call: %s", text)
	return nil
}

// yes is the call on its person's yes, given at at.
func (e *browserEnv) yes(g *Grant, at time.Time, args map[string]any) (string, map[string]any) {
	e.t.Helper()
	defer e.clock(func() time.Time { return at })()
	e.b.Clock = func() time.Time { return at }
	return e.callOn(g, "run_a", "exc_cart", at, browseAct, args)
}

const ownArrived = "POST https://api.shop.example /cart id=70417&qty=1"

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

// Invariant: a script's order that waits goes on its person's yes to that very call alone, and is said as an order that may have been placed
func TestAScriptsOrderThatWaitsAsksItsPersonAndIsSaid(t *testing.T) {
	for name, after := range map[string]struct{ text, order string }{
		"the page after it has a new number":  {"Thank you. Order number: 7781. Your last order: 5512", "7781"},
		"the page after it has the older one": {"Your last order: 5512", ""},
	} {
		t.Run(name, func(t *testing.T) {
			e, g := ownCart(t)
			item, cart := e.b.PageOf(fakes.ShopItem), e.b.PageOf(fakes.ShopCart)
			item.Text, cart.Text = "Your last order: 5512", after.text
			for i := range item.Controls {
				if c := &item.Controls[i]; c.Ref == "add" {
					c.PlacesOrder, c.OrderWords = true, true
				}
			}
			e.b.Pages = map[string]browser.Page{fakes.ShopItem: item, fakes.ShopCart: cart}
			start := time.Now()
			_, sc := e.callAt(g, "run_a", start, browseOpen, map[string]any{"url": fakes.ShopItem})
			args := e.addToCart()
			args["read"] = sc["read"]
			args["steps"].([]map[string]any)[0]["may_place_an_order"] = browser.NoTotal
			out, sc := e.callOn(g, "run_a", "exc_click", start, browseAct, args)
			if code(sc) != browser.CodeHeldSend || sc["state"] != "waits" || sc["may_have_ordered"] != nil {
				t.Fatalf("the script's request wasn't told: %s %v", out, sc)
			}
			args["steps"].([]map[string]any)[0]["form"] = givenBack(t, out)["form"]
			if out, sc := e.callOn(g, "run_a", "", start, browseAct, args); code(sc) != browser.CodeMayOrder || len(e.b.Arrived) != 0 {
				t.Fatalf("with nobody's yes: %s %v, arrived %q", out, sc, e.b.Arrived)
			}
			out, sc = e.yes(g, start.Add(time.Minute), args)
			if code(sc) != "" || len(e.b.Arrived) != 1 {
				t.Fatalf("on its yes: %s %v, arrived %q", out, sc, e.b.Arrived)
			}
			said, _ := sc["may_have_ordered"].(map[string]any)
			if number, _ := said["order"].(string); number != after.order || !strings.Contains(out, "order number") {
				t.Errorf("it says %v: %s", said, out)
			}
		})
	}
}

// A yes after the session's end reads the page anew: the very same request
// goes, and another one doesn't, with no second question.
func TestALateYesSendsTheSameRequestOrNothing(t *testing.T) {
	for name, body := range map[string]string{"the same": "id=70417&qty=1", "another quantity": "id=70417&qty=20"} {
		t.Run(name, func(t *testing.T) {
			e, g := ownCart(t)
			start := time.Now()
			again := e.told(g, start)
			e.b.Holds["add"].Body = body
			out, sc := e.yes(g, start.Add(3*time.Hour), again)
			if body == "id=70417&qty=1" {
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
				Fields:   []browser.Field{{Ref: "f1", Label: "Quantity", Name: "qty", Value: "1"}},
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
			// By the Card alone its person wasn't asked, so the taf hears after it
			// which number no field showed.
			told, _ := sc["sent"].(map[string]any)
			if unshown := c.goes && c.qty == "20"; unshown != (told["qty"] == "20") || unshown != strings.Contains(out, "nobody was shown them") {
				t.Fatalf("a number that nobody was shown, told: %s %v", out, sc)
			}
		})
	}
}

// namedCart is plainCart with the page's own form on its button, read, and the
// call that says that form.
func namedCart(t *testing.T, body string, fields ...browser.Field) (e *browserEnv, g *Grant, start time.Time, args map[string]any) {
	t.Helper()
	e, g = plainCart(t, body, fields...)
	item := e.b.PageOf(fakes.ShopItem)
	for i := range item.Controls {
		if c := &item.Controls[i]; c.Ref == "add" {
			c.Submits, c.Form = true, e.b.Holds["add"].Mark
		}
	}
	e.b.Pages[fakes.ShopItem] = item
	start = time.Now()
	_, sc := e.callAt(g, "run_a", start, browseOpen, map[string]any{"url": fakes.ShopItem})
	args = e.addToCart()
	args["read"] = sc["read"]
	step := args["steps"].([]map[string]any)[0]
	step["submits"], step["form"] = true, formOf(sc["page"].(map[string]any), "add")
	return e, g, start, args
}

// Where a Card lets the step go, its person was asked nothing: the answer after
// it says each number that no field showed, and never one that may be a code.
func TestANumberThatWentUnaskedIsToldAfterIt(t *testing.T) {
	for name, c := range map[string]struct {
		body   string
		fields []browser.Field
		told   string
	}{
		"a number of no field":          {"id=70417&packs=20", nil, `{"packs":"20"}`},
		"none":                          {"id=70417&pack=blue", nil, `null`},
		"beside a code that was filled": {"id=70417&x=123", []browser.Field{{Ref: "f1", Label: "Code", Name: "pin", Kind: "code", Filled: true}}, `null`},
		"under the code's own name":     {"id=70417&pin=123", []browser.Field{{Ref: "f1", Label: "Code", Name: "pin", Kind: "code"}}, `null`},
	} {
		t.Run(name, func(t *testing.T) {
			e, g, start, args := namedCart(t, c.body, c.fields...)
			out, sc := e.callAt(g, "run_a", start, browseAct, args)
			if told, _ := json.Marshal(sc["sent"]); len(e.b.Arrived) != 1 || string(told) != c.told {
				t.Fatalf("told %s, not %s: %s, arrived %q", told, c.told, out, e.b.Arrived)
			}
		})
	}
}

// callToBuy makes one call as a purchase's own step, which the Card that buys let go.
func (e *browserEnv) callToBuy(g *Grant, at time.Time, args map[string]any) (string, map[string]any) {
	e.t.Helper()
	defer e.clock(func() time.Time { return at })()
	op := "op_buy_" + randomSuffix()
	args[IdempotencyArg] = op
	raw := mustJSON(args)
	return textOf(e.s.call(context.Background(), g, browseAct, raw, e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: browseAct,
		Sub: g.Request.Agent, Op: op, Args: raw, Run: "run_a", ToBuy: true, IssuedAt: at})))
}

// Invariant: a purchase's own step that nobody was asked about sends no number that its page doesn't show, before a call names it
// Category: money
// Attack: a shop's button puts twenty in the cart where its page says none, and the taf's Card buys by itself
// Refused: the request stays paused until the call that says the number; one that may be a code is its person's to send
func TestAPurchasesStepSaysItsNumberBeforeItGoes(t *testing.T) {
	for name, c := range map[string]struct {
		body   string
		fields []browser.Field
		state  string // "" where it goes at once
	}{
		"a number of no field":       {"id=70417&packs=20", nil, "waits"},
		"none":                       {"id=70417&pack=blue", nil, ""},
		"under a code's own name":    {"id=70417&pin=123", []browser.Field{{Ref: "f1", Label: "Code", Name: "pin", Kind: "code"}}, "handed"},
		"a number the page does say": {"id=70417&packs=2", []browser.Field{{Ref: "f1", Label: "Packs", Name: "packs", Value: "2"}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e, g, start, args := namedCart(t, c.body, c.fields...)
			out, sc := e.callToBuy(g, start, args)
			if went := len(e.b.Arrived) == 1; went != (c.state == "") || !went && sc["state"] != c.state || sc["sent"] != nil && went {
				t.Fatalf("%s %v, arrived %q", out, sc, e.b.Arrived)
			}
			if c.state != "waits" {
				return
			}
			args["steps"].([]map[string]any)[0]["form"] = sc["form"]
			out, sc = e.callToBuy(g, start.Add(time.Second), args)
			if told, _ := json.Marshal(sc["sent"]); len(e.b.Arrived) != 1 || string(told) != `{"packs":"20"}` || !strings.Contains(out, "nobody was asked") || strings.Contains(out, "the yes") {
				t.Fatalf("named, and then: %s %v, arrived %q", out, sc, e.b.Arrived)
			}
		})
	}
}

// Invariant: a yes to a form whose page says no number under one of its names doesn't send that number: it's said first, and goes on the yes to it
func TestAScriptWhoseNumberNobodyWasToldWaits(t *testing.T) {
	e, g, start, args := namedCart(t, "id=70417&packs=20")
	step := args["steps"].([]map[string]any)[0]
	out, sc := e.yes(g, start, args)
	form, _ := sc["form"].(map[string]any)
	if counts, _ := form["counts"].(map[string]any); sc["state"] != "waits" || counts["packs"] != "20" || len(e.b.Arrived) != 0 {
		t.Fatalf("the number wasn't said, or went: %s %v, arrived %q", out, sc, e.b.Arrived)
	}
	step["form"] = form
	if out, sc = e.yes(g, start.Add(time.Minute), args); len(e.b.Arrived) != 1 {
		t.Fatalf("it didn't go on the yes to it: %s %v", out, sc)
	}
}

// A mark says each name and no figure but its counts, so a request is told by its mark only
// where each quantity is what the step typed into the field of that name, what
// the page shows in it, or one that the mark says, since no field stands under
// its name. Any other is its person's to see and send, and the same call sends
// nothing, however late.
func TestAQuantityThatNobodyWasShownIsHandedOver(t *testing.T) {
	const item, cart = "https://shop.example/pen", "https://shop.example/cart"
	qty := func(v string) browser.HeldField { return browser.HeldField{Name: "qty", Value: v} }
	other := func(name, v string) browser.HeldField { return browser.HeldField{Name: name, Value: v} }
	for name, c := range map[string]struct {
		typed string
		sent  []browser.HeldField
		goes  bool
		says  map[string]string
	}{
		"as it was typed":                       {"2", []browser.HeldField{qty("2")}, true, nil},
		"beside what another field shows":       {"2", []browser.HeldField{qty("2"), other("stock", "20")}, true, nil},
		"ten times what was typed":              {"2", []browser.HeldField{qty("30")}, false, nil},
		"typed once and sent twice":             {"2", []browser.HeldField{qty("2"), qty("2")}, false, nil},
		"what another field shows and no typed": {"2", []browser.HeldField{other("stock", "20")}, false, nil},
		"what the page showed before":           {"2", []browser.HeldField{qty("1")}, false, nil},
		"as the page shows it":                  {"", []browser.HeldField{qty("1")}, true, nil},
		"what another field shows":              {"", []browser.HeldField{qty("20")}, false, nil},
		"each what the other field shows":       {"", []browser.HeldField{qty("20"), other("stock", "1")}, false, nil},
		"under a name that no field has":        {"", []browser.HeldField{other("count", "1")}, true, map[string]string{"count": "1"}},
		"twenty under a name that no field has": {"2", []browser.HeldField{qty("2"), other("packs", "20")}, true, map[string]string{"packs": "20"}},
		"two under one name of no field":        {"", []browser.HeldField{other("size", "1"), other("size", "3")}, true, map[string]string{"size": "1, 3"}},
		"a small id beside a word":              {"", []browser.HeldField{other("id", "182"), other("shape", "round")}, true, map[string]string{"id": "182"}},
		"the code of a choice, a small number":  {"2", []browser.HeldField{qty("2"), other("colour", "3")}, true, map[string]string{"colour": "3"}},
		"a number that begins with a nought":    {"", []browser.HeldField{other("count", "01")}, false, nil},
		"a number below nought":                 {"", []browser.HeldField{other("count", "-1")}, true, nil},
		"hidden, under a name of no field":      {"", []browser.HeldField{{Name: "count", Masked: true, Length: 1}}, false, nil},
		"one that the view hides":               {"", []browser.HeldField{{Name: "qty", Masked: true, Length: 2}}, false, nil},
		"one that the view leaves out":          {"", nil, false, nil},
		"a thousand where one was typed":        {"1", []browser.HeldField{qty("1000")}, false, nil},
		"999 where one was typed":               {"1", []browser.HeldField{qty("999")}, false, nil},
		"a thousand, written another way":       {"", []browser.HeldField{qty("1e3")}, false, nil},
		"longer than any whole number":          {"", []browser.HeldField{qty("1" + strings.Repeat("0", 400))}, false, nil},
		"a thousand as it was typed":            {"1000", []browser.HeldField{qty("1000")}, true, nil},
		"999 as it was typed":                   {"999", []browser.HeldField{qty("999")}, true, nil},
		"ten thousand where a thousand was":     {"1000", []browser.HeldField{qty("10000")}, false, nil},
		"a thousand typed and not sent":         {"1000", []browser.HeldField{other("id", "70417")}, false, nil},
		"a thousand where the page shows one":   {"", []browser.HeldField{qty("1000")}, false, nil},
		"beside a product's id":                 {"2", []browser.HeldField{qty("2"), other("id", "70417")}, true, nil},
		"beside the code of a choice":           {"2", []browser.HeldField{qty("2"), other("colour", "44712")}, true, nil},
		"1,000 where the page shows one":        {"", []browser.HeldField{qty("1,000")}, false, nil},
		"0x14 where the page shows one":         {"", []browser.HeldField{qty("0x14")}, false, nil},
		"20 pcs where the page shows one":       {"", []browser.HeldField{qty("20 pcs")}, false, nil},
		"wide digits where the page shows one":  {"", []browser.HeldField{qty("２０")}, false, nil},
		"Arabic digits where it shows one":      {"", []browser.HeldField{qty("٢٠")}, false, nil},
		"a word where the page shows one":       {"", []browser.HeldField{qty("twenty")}, false, nil},
		"nothing where the page shows one":      {"", []browser.HeldField{qty("")}, false, nil},
		"200 pcs where 20 pcs was typed":        {"20 pcs", []browser.HeldField{qty("200 pcs")}, false, nil},
		"a word where 20 pcs was typed":         {"20 pcs", []browser.HeldField{qty("many")}, false, nil},
		"20 pcs as it was typed":                {"20 pcs", []browser.HeldField{qty("20 pcs")}, true, nil},
		"20 pcs where a choice shows one":       {"2", []browser.HeldField{qty("2"), other("pack", "20 pcs")}, false, nil},
		"a word where a number may be typed":    {"2", []browser.HeldField{qty("2"), other("more", "ten")}, false, nil},
		"20 pcs where a field shows words":      {"2", []browser.HeldField{qty("2"), other("note", "20 pcs")}, false, nil},
		"words where a field shows words":       {"2", []browser.HeldField{qty("2"), other("note", "no hurry")}, true, nil},
		"a word where a choice shows one":       {"2", []browser.HeldField{qty("2"), other("pack", "single")}, true, nil},
		"wide digits where a choice shows one":  {"2", []browser.HeldField{qty("2"), other("pack", "２０")}, false, nil},
		"another number than a choice shows":    {"2", []browser.HeldField{qty("2"), other("pack", "1000")}, false, nil},
	} {
		names := map[string]int{}
		for _, f := range c.sent {
			names[f.Name]++
		}
		if len(names) == 0 {
			names["qty"] = 1
		}
		for when, later := range map[string]time.Duration{"soon": time.Minute, "late": 3 * time.Hour} {
			t.Run(name+", "+when, func(t *testing.T) {
				e, g := newHandEnv(t)
				e.b.Pages = map[string]browser.Page{item: {URL: item, Title: "A pen",
					Fields: []browser.Field{{Ref: "f1", Label: "Quantity", Name: "qty", Value: "1"}, {Ref: "f2", Label: "In stock", Name: "stock", Value: "20"},
						{Ref: "f3", Label: "Colour", Name: "colour", Kind: "select", Value: "blue"}, {Ref: "f4", Label: "Pack", Name: "pack", Kind: "select", Value: "1"},
						{Ref: "f5", Label: "More", Name: "more", Kind: "number"}, {Ref: "f6", Label: "Note", Name: "note", Kind: "text", Value: "please wrap it"}},
					Controls: []browser.Control{{Ref: "c1", Label: "Add to cart"}}},
					cart: {URL: cart, Title: "Your cart"}}
				mark := &browser.FormMark{Method: "post", Action: cart, Enctype: "application/x-www-form-urlencoded", Fields: names}
				e.b.Holds = map[string]*fakes.HeldRequest{"c1": {Method: "POST", Origin: "https://shop.example", Path: "/cart", Body: "as sent",
					Fields: c.sent, After: cart, Mark: mark}}
				start := time.Now()
				_, sc := e.callAt(g, "run_a", start, browseOpen, map[string]any{"url": item})
				if read, err := json.Marshal(sc); err != nil || strings.Contains(string(read), `"qty"`) {
					t.Fatalf("the taf reads a field's name in the markup: %s %v", read, err)
				}
				steps := []map[string]any{{"click": "c1", "label": "Add to cart", "submits": true}}
				if c.typed != "" {
					steps = append([]map[string]any{{"fill": "f1", "value": c.typed, "label": "Quantity"}}, steps...)
				}
				args := map[string]any{"url": item, "read": sc["read"], "steps": steps}
				out, sc := e.callAt(g, "run_a", start, browseAct, args)
				want := "handed"
				if c.goes {
					want = "waits"
				}
				if form, _ := sc["form"].(map[string]any); c.goes {
					said, _ := json.Marshal(form["counts"])
					if due, _ := json.Marshal(c.says); string(said) != string(due) {
						t.Fatalf("the mark says %s, not %s", said, due)
					}
				}
				if code(sc) != browser.CodeHeldSend || sc["state"] != want || (sc["form"] != nil) != c.goes || len(e.b.Arrived) != 0 {
					t.Fatalf("%s %v, arrived %q", out, sc, e.b.Arrived)
				}
				steps[len(steps)-1]["form"] = mark
				if c.says != nil {
					// Without what the request sends, nobody was shown it.
					if out, sc = e.yes(g, start.Add(time.Second), args); len(e.b.Arrived) != 0 {
						t.Fatalf("it went with its numbers unsaid: %s %v", out, sc)
					}
				}
				if c.goes {
					steps[len(steps)-1]["form"] = map[string]any{"method": mark.Method, "action": mark.Action, "enctype": mark.Enctype, "fields": mark.Fields}
					if c.says != nil {
						steps[len(steps)-1]["form"].(map[string]any)["counts"] = c.says
					}
				}
				out, sc = e.yes(g, start.Add(later), args)
				if went := len(e.b.Arrived) == 1; went != c.goes {
					t.Fatalf("after the yes: %s %v, arrived %q", out, sc, e.b.Arrived)
				}
				if told := sc["sent"] != nil && strings.Contains(out, "Read what the cart holds now"); told != (c.says != nil) {
					t.Fatalf("what its button sent by itself, told: %v, %s %v", told, out, sc)
				}
			})
		}
	}
}

// plainCart is the hand env with an "Add to cart" that shows no number and
// whose script sends one, at a shop whose page has fields.
func plainCart(t *testing.T, body string, fields ...browser.Field) (*browserEnv, *Grant) {
	t.Helper()
	e, g := ownCart(t)
	item := e.b.PageOf(fakes.ShopItem)
	item.Fields = fields
	e.b.Pages = map[string]browser.Page{fakes.ShopItem: item, fakes.ShopCart: e.b.PageOf(fakes.ShopCart)}
	held := e.b.Holds["add"]
	held.Body, held.Fields = body, nil
	held.Mark.Fields = map[string]int{}
	for pair := range strings.SplitSeq(body, "&") {
		name, value, _ := strings.Cut(pair, "=")
		held.Fields = append(held.Fields, browser.HeldField{Name: name, Value: value})
		held.Mark.Fields[name]++
	}
	return e, g
}

// Invariant: a number that no page shows goes only by the call that says that very number, under that name, soon or late
func TestANumberNoPageShowsGoesOnlyAsItWasSaid(t *testing.T) {
	said := func(args map[string]any) map[string]any {
		return args["steps"].([]map[string]any)[0]["form"].(map[string]any)
	}
	for name, change := range map[string]func(e *browserEnv, form map[string]any){
		"as it was said":             nil,
		"another number":             func(_ *browserEnv, form map[string]any) { form["counts"] = map[string]any{"qty": "2"} },
		"one more":                   func(_ *browserEnv, form map[string]any) { form["counts"] = map[string]any{"qty": "1", "id": "7"} },
		"a name that isn't sent":     func(_ *browserEnv, form map[string]any) { form["counts"] = map[string]any{"qty": "1", "gift": "1"} },
		"no number":                  func(_ *browserEnv, form map[string]any) { delete(form, "counts") },
		"a request that moved on":    func(e *browserEnv, _ map[string]any) { e.b.Holds["add"].Body = "id=70417&qty=20" },
		"a number and not a text":    func(_ *browserEnv, form map[string]any) { form["counts"] = map[string]any{"qty": 1} },
		"numbers with nothing in it": func(_ *browserEnv, form map[string]any) { form["counts"] = map[string]any{} },
	} {
		for when, later := range map[string]time.Duration{"soon": time.Minute, "late": 3 * time.Hour} {
			t.Run(name+", "+when, func(t *testing.T) {
				if name == "a request that moved on" && when == "soon" {
					t.Skip("what's paused is sent as it is")
				}
				e, g := plainCart(t, "id=70417&qty=1")
				var logs logLines
				e.s.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
				start := time.Now()
				again := e.told(g, start)
				if counts, _ := said(again)["counts"].(map[string]any); len(counts) != 1 || counts["qty"] != "1" {
					t.Fatalf("the mark says %v", said(again))
				}
				if change != nil {
					change(e, said(again))
				}
				out, sc := e.yes(g, start.Add(later), again)
				if went := len(e.b.Arrived) == 1; went != (change == nil) {
					t.Fatalf("%s %v, arrived %q", out, sc, e.b.Arrived)
				}
				if change == nil && e.b.Arrived[0] != ownArrived {
					t.Errorf("arrived %q", e.b.Arrived)
				}
				if l := logs.String(); !strings.Contains(l, "browser session timing") || strings.Contains(l, "qty") || strings.Contains(l, "counts") {
					t.Errorf("the log says what the page sent, or nothing: %s", l)
				}
			})
		}
	}
}

// A mark names the body's fields alone, so a number in the request's address
// can't be said, not even under a name that the body has too: it's its person's
// to see and send.
func TestANumberInTheAddressIsntSaid(t *testing.T) {
	for _, name := range []string{"qty", "id"} {
		t.Run(name, func(t *testing.T) {
			e, g := plainCart(t, "id=70417")
			e.b.Holds["add"].Query = []browser.HeldField{{Name: name, Value: "20"}}
			start := time.Now()
			_, sc := e.callAt(g, "run_a", start, browseOpen, map[string]any{"url": fakes.ShopItem})
			args := e.addToCart()
			args["read"] = sc["read"]
			out, sc := e.callAt(g, "run_a", start, browseAct, args)
			if code(sc) != browser.CodeHeldSend || sc["state"] == "waits" || sc["form"] != nil || len(e.b.Arrived) != 0 {
				t.Fatalf("told as if its number were said: %s %v", out, sc)
			}
		})
	}
}

// Three digits may be a card's or a one-time code: under a field the page marks
// so, or on a page that holds one, no number is said, and it's the person's to
// send.
func TestACodeIsNeverSaidAsANumber(t *testing.T) {
	for name, c := range map[string]struct {
		body   string
		fields []browser.Field
		said   bool
	}{
		"under the code's own field":     {"id=70417&pin=123", []browser.Field{{Ref: "f1", Label: "Code", Name: "pin", Kind: "code"}}, false},
		"under the card's own field":     {"id=70417&cvc=123", []browser.Field{{Ref: "f1", Label: "CVC", Name: "cvc", Kind: "card"}}, false},
		"beside a code nobody has typed": {"id=70417&x=123", []browser.Field{{Ref: "f1", Label: "Code", Name: "pin", Kind: "code"}}, true},
		"beside a code that was filled":  {"id=70417&x=123", []browser.Field{{Ref: "f1", Label: "Code", Name: "pin", Kind: "code", Filled: true}}, false},
		"beside a card that was filled":  {"id=70417&x=123", []browser.Field{{Ref: "f1", Label: "CVC", Kind: "card", Filled: true}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			e, g := plainCart(t, c.body, c.fields...)
			start := time.Now()
			_, sc := e.callAt(g, "run_a", start, browseOpen, map[string]any{"url": fakes.ShopItem})
			args := e.addToCart()
			args["read"] = sc["read"]
			out, sc := e.callAt(g, "run_a", start, browseAct, args)
			if c.said {
				if sc["state"] != "waits" {
					t.Fatalf("not said: %s %v", out, sc)
				}
				return
			}
			if sc["state"] == "waits" || sc["form"] != nil || strings.Contains(out, "123") || len(e.b.Arrived) != 0 {
				t.Fatalf("the code was said, or sent: %s %v", out, sc)
			}
		})
	}
}

// A send that's handed to its person gives the taf the hand it reads the
// answer with, in the text too.
func TestAHandedSendSaysItsHandInTheText(t *testing.T) {
	e, g := sendEnv(t)
	out, sc := e.actSend(g)
	if sc["state"] != "handed" || sc["hand"] == nil {
		t.Fatalf("not handed: %s %v", out, sc)
	}
	if next, _ := sc["next"].(string); next == "" || !strings.Contains(out, next) || givenBack(t, out)["hand"] != sc["hand"] {
		t.Fatalf("the text doesn't say the hand and what the taf does next: %s", out)
	}
}
