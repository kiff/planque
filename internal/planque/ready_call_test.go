package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
)

// readyOn is KIFF's question asked with a browse_act call on read: the answer, as the relay gives it.
func readyOn(e *browserEnv, g *Grant, read any, steps ...map[string]any) map[string]any {
	e.t.Helper()
	params, _ := json.Marshal(map[string]any{"name": browseAct, "arguments": map[string]any{"url": fakes.ShopCheckoutFR, "read": read, "steps": steps}})
	return e.s.readyAnswer(context.Background(), g, params)
}

// controlOn is what the read of a page says of one of its controls.
func controlOn(sc map[string]any, ref string) map[string]any {
	for _, c := range sc["page"].(map[string]any)["controls"].([]any) {
		if c := c.(map[string]any); c["ref"] == ref {
			return c
		}
	}
	return nil
}

// turnedBack says out is the answer that turns a call back before anybody is asked: not ready, call true, code, and words.
func turnedBack(out map[string]any, code string) bool {
	words, _ := out["words"].(string)
	return out["ready"] == false && out["call"] == true && out["code"] == code && strings.HasPrefix(words, "Not asked and not made")
}

// Invariant: what the page's kept read already shows is wrong in a call is said before anybody is asked about it, every step's fault in one answer, and never of a call written as the read gives it
//
// Category: authority
// Attack: a person says yes to a call that the press then refuses for a fault the read showed all along, one fault per yes, their yeses lost
// Refused: KIFF's question before the yes is answered not ready, call true, naming each step's fault at once, and nothing reaches the browser
func TestEveryFaultTheReadShowsIsSaidBeforeAnybodyIsAsked(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopCheckoutFR})
	read, cmd := sc["read"], controlOn(sc, "cmd")
	if cmd["may_place_an_order"] == nil {
		t.Fatalf("the read doesn't say what the press may do: %v", cmd)
	}
	sent := e.b.Sent()

	// Two steps, two faults: one answer names both.
	out := readyOn(e, g, read, map[string]any{"fill": "email", "value": "x", "label": "Mail"}, map[string]any{"click": "cmd", "label": "Commander", "submits": true})
	words, _ := out["words"].(string)
	if !turnedBack(out, browser.CodeLabelMismatch) || !strings.Contains(words, "step 1: email is the field \"Courriel\"") || !strings.Contains(words, "step 2: cmd may place an order") {
		t.Fatalf("two faults: %v", out)
	}

	// The total said otherwise than the read gives it.
	if out := readyOn(e, g, read, map[string]any{"click": "cmd", "label": "Commander", "submits": true, "may_place_an_order": "0.01 EUR"}); !turnedBack(out, browser.CodeMayOrder) {
		t.Fatalf("another total: %v", out)
	}

	// A press that may order, not the call's last step.
	press := map[string]any{"click": "cmd", "label": "Commander", "submits": true, "may_place_an_order": cmd["may_place_an_order"]}
	if cmd["saved_way_to_pay"] != nil {
		press["saved_way_to_pay"] = cmd["saved_way_to_pay"]
	}
	fill := map[string]any{"fill": "email", "value": "x", "label": "Courriel"}
	if out := readyOn(e, g, read, press, fill); !turnedBack(out, CodeBadArguments) {
		t.Fatalf("a step after the press: %v", out)
	}

	// Written as the read gives it: ready, as today, and the person is asked.
	if out := readyOn(e, g, read, fill, press); out["ready"] != true || len(out) != 1 {
		t.Fatalf("written as the read gives it: %v", out)
	}
	if e.b.Sent() != sent {
		t.Fatalf("asking reached the browser: %d steps", e.b.Sent()-sent)
	}
}

// Invariant: a press that sends a form the read marks, with its form unnamed, is said before the yes, so the yes covers the send and nobody is asked again after it
func TestAPressThatSendsAMarkedFormUnnamedIsSaidBeforeTheYes(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	const ship = "https://shop.example/ship"
	mark := &browser.FormMark{Method: "post", Action: ship}
	e.b.Pages = map[string]browser.Page{ship: {URL: ship, Title: "Delivery", Text: "Where to?",
		Fields:   []browser.Field{{Ref: "city", Label: "City", Kind: "text", Form: mark}},
		Controls: []browser.Control{{Ref: "go", Label: "Continue", Submits: true, Form: mark}}}}
	_, sc := e.call(g, browseOpen, map[string]any{"url": ship})
	fill := map[string]any{"fill": "city", "value": "Paris", "label": "City"}
	out := readyOn(e, g, sc["read"], fill, map[string]any{"click": "go", "label": "Continue", "submits": true})
	if !turnedBack(out, browser.CodeFormMismatch) || !strings.Contains(out["words"].(string), "step 2: go sends its form") {
		t.Fatalf("a marked form unnamed: %v", out)
	}
	if out := readyOn(e, g, sc["read"], fill, map[string]any{"click": "go", "label": "Continue", "submits": true, "form": mark}); out["ready"] != true {
		t.Fatalf("its form named: %v", out)
	}
}

// Invariant: a label that may be a person's own detail is kept only as a digest, and a step that names it is checked by that digest, its words never said back
//
// Category: privacy
// Attack: a saved address or card shown as a choice's label kept in words for a week
// Refused: the kept read holds a digest of it; a step with the right label is ready, one with another is named without the kept label
func TestALabelThatIsAPersonsDetailIsKeptAsADigest(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	const pick = "https://shop.example/pick"
	e.b.Pages = map[string]browser.Page{pick: {URL: pick, Title: "Delivery", Text: "Choose.",
		Fields:   []browser.Field{{Ref: "saved", Label: "12 Rue des Lilas, Paris", Kind: "radio"}, {Ref: "name", Label: "Ada Lovelace", Kind: "text", Personal: true}},
		Controls: []browser.Control{{Ref: "go", Label: "Continue"}}}}
	_, sc := e.call(g, browseOpen, map[string]any{"url": pick})
	read, showing := cutShowing(sc["read"].(string))
	r, err := e.s.shownNamed(context.Background(), g, read, showing)
	if err != nil || r == nil || r.Page == nil {
		t.Fatalf("no kept structure: %v %v", r, err)
	}
	kept, _ := json.Marshal(r)
	if strings.Contains(string(kept), "Rue des Lilas") || strings.Contains(string(kept), "Lovelace") || strings.Contains(string(kept), "Choose.") {
		t.Fatalf("a person's detail kept as words: %s", kept)
	}
	if !strings.Contains(string(kept), "Continue") {
		t.Fatalf("the structure isn't kept: %s", kept)
	}
	if out := readyOn(e, g, sc["read"], map[string]any{"check": "saved", "label": "12  Rue des Lilas, Paris"}); out["ready"] != true {
		t.Fatalf("the saved choice named as the read gives it: %v", out)
	}
	out := readyOn(e, g, sc["read"], map[string]any{"fill": "name", "value": "x", "label": "Grace Hopper"})
	if !turnedBack(out, browser.CodeLabelMismatch) || strings.Contains(out["words"].(string), "#") || strings.Contains(out["words"].(string), "Lovelace") {
		t.Fatalf("another label: %v", out)
	}
}

// Invariant: a call whose read can't be checked whole is asked to read the page again before anybody is asked, since a yes on it would be refused
func TestACallOnAReadThatCantBeCheckedIsAskedToReadAgain(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopCheckoutFR})
	unsaid := map[string]any{"click": "cmd"}
	for name, read := range map[string]any{"no read": "", "a read nobody kept": "0123456789abcdef.0123456789ab"} {
		if out := readyOn(e, g, read, unsaid); !turnedBack(out, browser.CodePageChanged) || !strings.Contains(out["words"].(string), "Read the page again") {
			t.Errorf("%s: %v", name, out)
		}
	}
	// A read kept before the structure was: the same.
	read, showing := cutShowing(sc["read"].(string))
	r, _ := e.s.shownNamed(context.Background(), g, read, showing)
	r.Page = nil
	if err := putDoc(context.Background(), e.s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skShownRead(g, read) + "#" + showing, TTL: e.s.now().Add(shownKept).Unix()}, r, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	if out := readyOn(e, g, sc["read"], unsaid); !turnedBack(out, browser.CodePageChanged) {
		t.Fatalf("a read kept with no structure: %v", out)
	}
	// Past its seven days, a read is gone with its structure.
	_, sc = e.call(g, browseOpen, map[string]any{"url": fakes.ShopCheckoutFR})
	later := time.Now().Add(shownKept + time.Hour)
	e.kv.Now = func() time.Time { return later }
	if out := readyOn(e, g, sc["read"], unsaid); !turnedBack(out, browser.CodePageChanged) {
		t.Fatalf("a read past its seven days: %v", out)
	}
}

// Invariant: where the question carries no call, another tool, or comes with a browser that doesn't tell the taf what a press needs, the answer is today's
func TestTheQuestionAnswersAsTodayWithNoCallToCheck(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	_, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopCheckoutFR})
	unsaid := map[string]any{"click": "cmd"}
	ready := func(name string, out map[string]any) {
		t.Helper()
		if out["ready"] != true || len(out) != 1 {
			t.Errorf("%s: %v", name, out)
		}
	}
	ready("no call", e.s.readyAnswer(context.Background(), g, nil))
	ready("a call with no name", e.s.readyAnswer(context.Background(), g, json.RawMessage(`{"arguments":{}}`)))
	ready("the name alone", e.s.readyAnswer(context.Background(), g, json.RawMessage(`{"name":"browse_act"}`)))
	other, _ := json.Marshal(map[string]any{"name": browseOpen, "arguments": map[string]any{"url": fakes.ShopCheckoutFR, "read": sc["read"], "steps": []any{unsaid}}})
	ready("another tool", e.s.readyAnswer(context.Background(), g, other))

	older := newBrowserEnv(t)
	og := older.connect()
	older.b.Contract = browser.OrderFactsContract - 1
	_, osc := older.call(og, browseOpen, map[string]any{"url": fakes.ShopCheckoutFR})
	ready("a browser that doesn't tell the taf", readyOn(older, og, osc["read"], unsaid))
}

// Invariant: every field, control and link of a read, written in a step just as the read gives it, is ready: no call that can't be written better is turned back
//
// Category: authority
// Attack: a call written as the read gives it, refused before its yes each time, so its person is never asked
// Refused: nothing; a label that begins with "#" is the page's own words, and a form no step can name isn't asked for
func TestEachPartWrittenAsTheReadGivesItIsReady(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	const book = "https://shop.example/book"
	nowhere := &browser.FormMark{Host: ""}
	e.b.Pages = map[string]browser.Page{book: {URL: book, Title: "Book", Text: "A table.",
		Fields: []browser.Field{
			{Ref: "n", Label: "# of guests", Kind: "number", Form: nowhere},
			{Ref: "mail", Label: "Email", Kind: "email", Personal: true},
			{Ref: "pick", Label: "12 Rue des Lilas", Kind: "radio"},
			{Ref: "note", Label: "#1 wish", Kind: "text"}},
		Controls: []browser.Control{{Ref: "go", Label: "Book", Submits: true, Form: nowhere}, {Ref: "more", Label: "Show more"}},
		Links:    []browser.Link{{Ref: "help", Label: "Help", URL: "https://shop.example/help"}}}}
	_, sc := e.call(g, browseOpen, map[string]any{"url": book})
	page := sc["page"].(map[string]any)
	steps := map[string]map[string]any{}
	for _, f := range page["fields"].([]any) {
		f := f.(map[string]any)
		st := map[string]any{"fill": f["ref"], "value": "x", "label": f["label"]}
		switch {
		case f["kind"] == "radio":
			st = map[string]any{"check": f["ref"], "label": f["label"]}
		case f["personal"] == true:
			st["submits"] = true
		}
		steps["field "+f["ref"].(string)] = st
	}
	for _, c := range page["controls"].([]any) {
		c := c.(map[string]any)
		st := map[string]any{"click": c["ref"], "label": c["label"]}
		if c["submits"] == true {
			st["submits"] = true
		}
		for _, k := range []string{"may_place_an_order", "saved_way_to_pay"} {
			if c[k] != nil {
				st[k] = c[k]
			}
		}
		steps["control "+c["ref"].(string)] = st
	}
	for _, l := range page["links"].([]any) {
		l := l.(map[string]any)
		steps["link "+l["ref"].(string)] = map[string]any{"click": l["ref"], "label": l["label"], "to": "shop.example"}
	}
	if len(steps) != 7 {
		t.Fatalf("the read gave %d parts: %v", len(steps), page)
	}
	for name, st := range steps {
		if out := readyOn(e, g, sc["read"], st); out["ready"] != true {
			t.Errorf("%s, written as the read gives it: %v", name, out)
		}
	}
}

// Invariant: a call that would spend its person's yes on a form it can't send whole is turned back before anybody is asked: a
// press whose form would also send a field the read shows filled that no step wrote, and a fill that no press of the call sends,
// since each call opens its page anew. The whole form in one call is ready, and another form's fields aren't asked for
//
// Category: authority
// Attack: one order spread over four yeses, each going stale or refused after its person said yes, nothing bought
// Refused: each such call answers not ready, call true, naming the field, and nothing reaches the browser
func TestAFormSentWholeInOneCallIsTheOnlyOneAsked(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	const order = "https://shop.example/order"
	mark := &browser.FormMark{Host: "https://shop.example"}
	e.b.Pages = map[string]browser.Page{order: {URL: order, Title: "Your order", Text: "Blue pens",
		Fields: []browser.Field{
			{Ref: "qty", Name: "qty", Label: "Quantity", Kind: "number", Value: "5", Form: mark, Sends: "the order"},
			{Ref: "line1", Name: "line1", Label: "Address", Kind: "text", Personal: true, Form: mark, Sends: "the order"},
			// A box with no name shows the total: a browser never sends it, so no call has to write it.
			{Ref: "total", Label: "Total", Kind: "text", Value: "6.25", Form: mark, Sends: "the order"},
			{Ref: "q", Name: "q", Label: "Search", Kind: "search", Value: "pens", Sends: "a search"},
			{Ref: "mail", Name: "email", Label: "Email", Kind: "email", Value: "set by the site", Form: mark, Sends: "a sign-in"},
			{Ref: "pw", Name: "password", Label: "Password", Kind: "password", Form: mark, Sends: "a sign-in"}},
		Controls: []browser.Control{
			{Ref: "go", Label: "Continue to payment", Submits: true, Form: mark, Sends: "the order"},
			{Ref: "find", Label: "Find", Submits: true, Sends: "a search"},
			{Ref: "in", Label: "Sign in", Submits: true, Form: mark, Sends: "a sign-in"}}}}
	_, sc := e.call(g, browseOpen, map[string]any{"url": order})
	read := sc["read"]
	qty := map[string]any{"fill": "qty", "value": "5", "label": "Quantity"}
	addr := map[string]any{"fill": "line1", "value": "1 rue du Test", "label": "Address", "submits": true}
	press := map[string]any{"click": "go", "label": "Continue to payment", "submits": true, "form": controlOn(sc, "go")["form"]}
	sent := e.b.Sent()

	for name, c := range map[string]struct {
		steps []map[string]any
		code  string
		says  string
	}{
		"the address alone":            {[]map[string]any{addr}, codeFillUnsent, `step 1: each call opens its page anew, so what it writes in line1 is gone`},
		"the press alone":              {[]map[string]any{press}, browser.CodeFormUnsaid, `step 1: the form holds something of your person's, and it also sends what the page has in "Quantity" (qty)`},
		"the address and the press":    {[]map[string]any{addr, press}, browser.CodeFormUnsaid, `step 2: the form holds something of your person's, and it also sends what the page has in "Quantity" (qty)`},
		"the quantity, then the press": {[]map[string]any{qty, press}, "", ""},
		// What isn't sure is left to the press: a line break typed sends its form, another click after a fill may act, and a
		// form that holds a secret isn't taken by a yes alone.
		"a search typed with its Enter":           {[]map[string]any{{"fill": "q", "value": "pens\n", "label": "Search", "keys": true, "submits": true}}, "", ""},
		"the address, then another click":         {[]map[string]any{addr, {"click": "find", "label": "Find", "submits": true}}, "", ""},
		"a sign-in's press, its email the site's": {[]map[string]any{{"click": "in", "label": "Sign in", "submits": true, "form": controlOn(sc, "in")["form"]}}, "", ""},
	} {
		out := readyOn(e, g, read, c.steps...)
		if c.code == "" {
			if out["ready"] != true {
				t.Errorf("%s: %v", name, out)
			}
			continue
		}
		if words, _ := out["words"].(string); !turnedBack(out, c.code) || !strings.Contains(words, c.says) || strings.Contains(words, "Search") {
			t.Errorf("%s: %v", name, out)
		}
	}
	// The whole form, in one call: ready, and the search form's filled box isn't asked for.
	if out := readyOn(e, g, read, qty, addr, press); out["ready"] != true || len(out) != 1 {
		t.Fatalf("the whole form in one call: %v", out)
	}
	if e.b.Sent() != sent {
		t.Fatalf("asking reached the browser: %d steps", e.b.Sent()-sent)
	}
}
