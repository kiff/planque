package planque

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
)

// stepsOn counts the steps the fake worker ran on ref.
func stepsOn(b *fakes.Browser, ref string) int {
	n := 0
	for _, s := range b.Steps {
		if s.Step.Ref() == ref {
			n++
		}
	}
	return n
}

// Invariant: a browse_act step that may have sent, and ended without a known outcome, is never pressed again blind in
// the same run on the same page: the answer says outcome_unknown in data, and the next call with that step is refused
// before anything runs, while a fill or another run still goes.
// Category: money and sends
// Attack: a taf told "what the page did isn't known" presses Submit again, and the order or message goes twice
func TestAnUnknownActIsNotPressedAgainBlind(t *testing.T) {
	e := newBrowserEnv(t)
	e.run = "run_a"
	g := e.connect()
	e.b.Fail = map[string]error{"add": errors.New("the page stopped answering")}
	steps := []map[string]any{{"fill": "qty", "value": "2", "label": "Quantity"}, {"click": "add", "label": "Add to cart", "submits": true}}
	act := func(st []map[string]any) (string, map[string]any) {
		return e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": st})
	}
	out, sc := act(steps)
	if code(sc) != browser.CodeOutcomeUnknown || sc["step"] != float64(2) || sc["steps_run"] != float64(1) || sc["site"] != "shop.example" || !strings.Contains(out, "isn't known") {
		t.Fatalf("a step that failed mid-way: %s %v", out, sc)
	}
	if n := stepsOn(e.b, "add"); n != 1 {
		t.Fatalf("add ran %d times, want 1", n)
	}
	// The same press again, in the same run, on the same page: refused before it runs, in data and words.
	e.b.Fail = nil
	out, sc = act(steps)
	if code(sc) != browser.CodeOutcomeUnknown || sc["steps_run"] != float64(1) || !strings.Contains(out, "step 2") || !strings.Contains(out, "ask the person") {
		t.Fatalf("the same press again: %s %v", out, sc)
	}
	if n := stepsOn(e.b, "add"); n != 1 {
		t.Fatalf("add ran %d times after the refusal, want 1", n)
	}
	// Alone, too: nothing runs.
	if _, sc = act(steps[1:]); code(sc) != browser.CodeOutcomeUnknown || sc["sent"] != false {
		t.Fatalf("the press alone: %v", sc)
	}
	// A fill on that page still runs: the taf can fix the form.
	if _, sc = act(steps[:1]); code(sc) != "" {
		t.Fatalf("a fill on the page: %v", sc)
	}
	// Another run isn't refused.
	e.run = "run_b"
	if _, sc = act(steps[1:]); code(sc) != "" || stepsOn(e.b, "add") != 2 {
		t.Fatalf("another run: %v (add ran %d)", sc, stepsOn(e.b, "add"))
	}
}

// Invariant: when a later step of a call fails unknown, every step that could send before it in that call is marked
// too: a "Save for later" pressed before a failed "Add to cart" isn't pressed again blind
// Category: money and sends
// Attack: only the failed step is marked, so the taf's retry of the earlier press sends it twice
func TestAStepThatSentBeforeAnUnknownOneIsNotPressedAgain(t *testing.T) {
	e := newBrowserEnv(t)
	e.run = "run_a"
	g := e.connect()
	// The item page with a press that stays on it ("Save for later"), before "Add to cart".
	item := browser.Page{URL: fakes.ShopItem, Title: "Blue pen", Text: "Blue pen. 1.25 EUR each. In stock.",
		Controls: []browser.Control{{Ref: "add", Label: "Add to cart", Submits: true}},
		Links:    []browser.Link{{Ref: "save", Label: "Save for later", URL: fakes.ShopItem}}}
	e.b.Pages = map[string]browser.Page{fakes.ShopItem: item}
	e.b.Fail = map[string]error{"add": errors.New("the page stopped answering")}
	steps := []map[string]any{{"click": "save", "label": "Save for later", "to": "shop.example"}, {"click": "add", "label": "Add to cart", "submits": true}}
	act := func(st []map[string]any) (string, map[string]any) {
		return e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": st})
	}
	out, sc := act(steps)
	if code(sc) != browser.CodeOutcomeUnknown || sc["step"] != float64(2) || sc["steps_run"] != float64(1) {
		t.Fatalf("a later step that failed: %s %v", out, sc)
	}
	// The earlier step, alone, on the same page, in the same run: refused before it runs.
	e.b.Fail = nil
	if out, sc = act(steps[:1]); code(sc) != browser.CodeOutcomeUnknown || sc["sent"] != false {
		t.Fatalf("the earlier step again: %s %v", out, sc)
	}
	if n := stepsOn(e.b, "save"); n != 1 {
		t.Fatalf("save ran %d times, want 1", n)
	}
}

// Invariant: with no run (a direct call), the mark lapses after unknownKept, as a pay's unknown checkout does
// Category: money and sends
// Attack: a mark that never lapses keeps a page's button refused for good
func TestAnUnknownActsMarkLapsesWithNoRun(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	e.b.Fail = map[string]error{"add": errors.New("the page stopped answering")}
	st := []map[string]any{{"click": "add", "label": "Add to cart", "submits": true}}
	act := func() map[string]any {
		_, sc := e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": st})
		return sc
	}
	if sc := act(); code(sc) != browser.CodeOutcomeUnknown {
		t.Fatalf("first: %v", sc)
	}
	e.b.Fail = nil
	if sc := act(); code(sc) != browser.CodeOutcomeUnknown || stepsOn(e.b, "add") != 1 {
		t.Fatalf("within the day: %v", sc)
	}
	// The mark as the store holds it a day later: its TTL past (a permit minted then would be, too, so the
	// store's clock moves, not planque's).
	sk := skActUnsure(g.ID, "", fakes.ShopItem, browser.Step{Click: "add", Label: "Add to cart", Submits: true})
	it, ok, err := e.s.KV.Get(context.Background(), tenantPK(g.Tenant), sk)
	if err != nil || !ok || it.TTL < time.Now().Add(unknownKept-time.Minute).Unix() {
		t.Fatalf("the mark: %v %v ttl=%d", ok, err, it.TTL)
	}
	it.TTL = time.Now().Add(-time.Second).Unix()
	if err := e.s.KV.Put(context.Background(), it, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if sc := act(); code(sc) != "" || stepsOn(e.b, "add") != 2 {
		t.Fatalf("past unknownKept: %v", sc)
	}
}

// Invariant: the mark is the step as the person reads it on the page's address, never its ref (a new read renumbers
// refs) nor the query (a session id in it doesn't make it another page)
// Category: money and sends
// Attack: the taf reads the page again and presses the same button under its new ref
func TestAnUnknownActsMarkIsTheLabelNotTheRef(t *testing.T) {
	press := browser.Step{Click: "c7", Label: "Place order", Submits: true}
	renumbered := browser.Step{Click: "c12", Label: "Place order", Submits: true}
	if skActUnsure("g", "r", "https://Shop.example/checkout?s=1#top", press) != skActUnsure("g", "r", "https://shop.example/checkout?s=2", renumbered) {
		t.Fatal("a renumbered ref or another query made it another step")
	}
	for name, other := range map[string]string{
		"another run":   skActUnsure("g", "r2", "https://shop.example/checkout", press),
		"another page":  skActUnsure("g", "r", "https://shop.example/cart", press),
		"another label": skActUnsure("g", "r", "https://shop.example/checkout", browser.Step{Click: "c7", Label: "Apply code"}),
	} {
		if other == skActUnsure("g", "r", "https://shop.example/checkout", press) {
			t.Errorf("%s keyed the same", name)
		}
	}
	for _, st := range []browser.Step{{Fill: "q", Label: "Quantity"}, {Select: "s", Option: "x", Label: "Size"}, {Tick: "t", Label: "Gift"}, {Scroll: "down"}, {Back: true}, {Press: "f", Key: "Escape", Label: "Search"}} {
		if stepSends(st) {
			t.Errorf("%+v is marked as sending", st)
		}
	}
	for _, st := range []browser.Step{press, {Click: "l", Label: "Next"}, {Press: "f", Key: "Enter", Label: "Search"}, {Fill: "m", Label: "Message", Submits: true}} {
		if !stepSends(st) {
			t.Errorf("%+v isn't marked as sending", st)
		}
	}
}

// Invariant: the owner's Chrome's "may have run" ending (page_too_large) is the same unknown: outcome_unknown in data,
// and the same click isn't sent to the Chrome again in the run
// Category: money and sends
// Attack: the taf presses again after "Don't repeat it", in the person's own browser
func TestAChromeActThatMayHaveRunIsNotSentAgain(t *testing.T) {
	c := newChromeRig(t)
	g := c.grant(t)
	c.answer = func(step map[string]any) (bool, map[string]any, string) {
		if step["op"] == "act" {
			return false, nil, "page_too_large"
		}
		return true, plainPage("rd_1"), ""
	}
	c.online(t)
	_, sc := c.call(g, browseOpen, map[string]any{"url": "https://shop.example/"})
	read := sc["read"].(string)
	acts := func() int {
		n := 0
		for _, op := range c.ops() {
			if op == "act" {
				n++
			}
		}
		return n
	}
	click := []any{map[string]any{"click": "c1", "label": "Search"}}
	state, res := c.callState(g, browseAct, map[string]any{"url": "https://shop.example/", "read": read, "steps": click})
	if sc, _ := res.(map[string]any)["structuredContent"].(map[string]any); state != OpUnknown || code(sc) != browser.CodeOutcomeUnknown || sc["step"] != 1 {
		t.Fatalf("may have run: %s %v", state, res)
	}
	if n := acts(); n != 1 {
		t.Fatalf("acts sent: %d", n)
	}
	state, res = c.callState(g, browseAct, map[string]any{"url": "https://shop.example/", "read": read, "steps": click})
	out, _ := textOf(res)
	if sc, _ := res.(map[string]any)["structuredContent"].(map[string]any); state != OpNotSent || code(sc) != browser.CodeOutcomeUnknown || !strings.Contains(out, "ask the person") {
		t.Fatalf("the same click again: %s %q %v", state, out, res)
	}
	if n := acts(); n != 1 {
		t.Fatalf("the click was sent to the Chrome again: %d acts", n)
	}
}

// Invariant: a step that can send, whose unknown mark can't be read, doesn't run: an unread mark is never read as none
// Category: money and sends
// Attack: a store that briefly fails lets a taf press Submit again on the page an earlier call ended unknown on
func TestAnUnknownActsMarkThatCantBeReadRefusesTheStep(t *testing.T) {
	e := newBrowserEnv(t)
	e.run = "run_a"
	g := e.connect()
	f := e.faulty()
	f.set(func(_, sk string) bool { return strings.HasPrefix(sk, "ACTUNSURE#") }, nil)
	act := func(st []map[string]any) (string, map[string]any) {
		return e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": st})
	}
	press := map[string]any{"click": "add", "label": "Add to cart", "submits": true}
	out, sc := act([]map[string]any{press})
	if code(sc) != CodeRecordUnavailable || !strings.Contains(out, "doesn't run") {
		t.Fatalf("a press whose mark can't be read: %s %v", out, sc)
	}
	if n := stepsOn(e.b, "add"); n != 0 {
		t.Fatalf("add ran %d times with its mark unread, want 0", n)
	}
	// A fill that doesn't send reads no mark, so it still runs.
	if _, sc = act([]map[string]any{{"fill": "qty", "value": "2", "label": "Quantity"}}); code(sc) != "" {
		t.Fatalf("a fill while marks can't be read: %v", sc)
	}
	// Once the store answers, the press runs: nothing was marked.
	f.set(nil, nil)
	if _, sc = act([]map[string]any{press}); code(sc) != "" || stepsOn(e.b, "add") != 1 {
		t.Fatalf("the press once the store answers: %v (add ran %d)", sc, stepsOn(e.b, "add"))
	}
}

// Invariant: a mark whose first write fails is written on the second try, so one store blip doesn't leave a press unmarked
// Category: money and sends
// Attack: the store drops the mark's write once, and the taf presses Submit again blind
func TestAnUnknownActsMarkIsWrittenOnASecondTry(t *testing.T) {
	e := newBrowserEnv(t)
	e.run = "run_a"
	g := e.connect()
	f := e.faulty()
	failed := 0
	f.set(nil, func(it store.Item) bool {
		if strings.HasPrefix(it.SK, "ACTUNSURE#") && failed == 0 {
			failed++
			return true
		}
		return false
	})
	e.b.Fail = map[string]error{"add": errors.New("the page stopped answering")}
	press := []map[string]any{{"click": "add", "label": "Add to cart", "submits": true}}
	act := func() map[string]any {
		_, sc := e.call(g, "browse_act", map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": press})
		return sc
	}
	if sc := act(); code(sc) != browser.CodeOutcomeUnknown || failed != 1 {
		t.Fatalf("the press that ended unknown: %v (writes failed: %d)", sc, failed)
	}
	e.b.Fail = nil
	if sc := act(); code(sc) != browser.CodeOutcomeUnknown || stepsOn(e.b, "add") != 1 {
		t.Fatalf("the press again after one failed write: %v (add ran %d)", sc, stepsOn(e.b, "add"))
	}
}
