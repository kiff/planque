package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// Invariant: a press that may place an order runs only on its person's yes to that very call, as the call's last step
func TestAPressThatMayOrderGoesOnItsOwnYesAndLast(t *testing.T) {
	press := browser.Step{Click: "c1", MayOrder: "15.00 EUR"}
	fill := browser.Step{Fill: "f1", Value: "x"}
	for name, c := range map[string]struct {
		steps    []browser.Step
		approval string
		code     string
	}{
		"nobody approved this call":  {[]browser.Step{fill, press}, "", browser.CodeMayOrder},
		"its person did":             {[]browser.Step{fill, press}, "exc_1", ""},
		"a step follows it":          {[]browser.Step{press, fill}, "exc_1", CodeBadArguments},
		"a step follows, and no yes": {[]browser.Step{press, fill}, "", CodeBadArguments},
		"no step of it may order":    {[]browser.Step{fill, {Click: "c2"}}, "", ""},
	} {
		if code, why := orderAsk(c.steps, c.approval); code != c.code || (code != "") != (why != "") {
			t.Errorf("%s: %q (%s), want %q", name, code, why, c.code)
		}
	}
}

// Invariant: an order that a press may have placed is said, with its total and its new number, and never where nothing says so
func TestAnOrderThatMayHaveBeenPlacedIsSaid(t *testing.T) {
	press := browser.Step{Click: "c1", MayOrder: "15.00 EUR"}
	sends := browser.Step{Click: "c1", Form: []byte(`{"host":"https://shop.example"}`)}
	before := browser.Page{Text: "Your last order 5512"}
	for name, c := range map[string]struct {
		ends   func(*orderSeen)
		number any
		words  string
	}{
		"a marked press, and a number": {func(o *orderSeen) { o.left(press, before, browser.Page{Text: "Thank you. Order 7781"}) }, "7781", "An order may have been placed"},
		"a marked press, and the older number stands first": {func(o *orderSeen) {
			o.left(press, before, browser.Page{Text: "Last order 5512. Order number: 7781"})
		}, "7781", "An order may have been placed"},
		"another press that sent a form":         {func(o *orderSeen) { o.left(sends, before, browser.Page{Text: "Order 7781"}) }, "7781", "An order may have been placed"},
		"a marked press, and no new number":      {func(o *orderSeen) { o.left(press, before, before) }, nil, "shows no new order number"},
		"a marked press nobody knows the end of": {func(o *orderSeen) { o.unread(press) }, nil, "An order may have been placed"},
		"another press nobody knows the end of":  {func(o *orderSeen) { o.unread(sends) }, nil, ""},
		"a press that sent nothing": {func(o *orderSeen) {
			o.left(browser.Step{Click: "c1"}, before, browser.Page{Text: "Order 7781"})
		}, nil, ""},
		"no press ran": {func(*orderSeen) {}, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			o := &orderSeen{}
			c.ends(o)
			got := o.says(browserAnswer(map[string]any{"steps_run": 1})).(map[string]any)
			text := got["content"].([]map[string]string)[0]["text"]
			said, _ := got["structuredContent"].(map[string]any)["may_have_ordered"].(map[string]any)
			if said["order"] != c.number || c.words == "" && strings.Contains(strings.ToLower(text), "order") || !strings.Contains(text, c.words) {
				t.Errorf("it says %q, with %v", text, said)
			}
			if o.may && strings.HasPrefix(c.words, "An order") && said["total"] != "15.00 EUR" {
				t.Errorf("without the page's total: %v", said)
			}
		})
	}
}
