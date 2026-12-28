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

// Invariant: a page with an order's number after a press that wasn't the pay is told as an order that may have been placed
func TestAnOrderThatMayHaveBeenPlacedIsSaid(t *testing.T) {
	press := browser.Step{Click: "c1", MayOrder: "15.00 EUR"}
	sends := browser.Step{Click: "c1", Form: []byte(`{"host":"https://shop.example"}`)}
	before := browser.Page{Text: "Your last order 5512"}
	for name, c := range map[string]struct {
		last   browser.Step
		after  string
		ran    int
		state  string
		number any
		words  string
	}{
		"a marked press, and a number":           {press, "Thank you. Order 7781", 1, OpDone, "7781", "An order may have been placed"},
		"another press that sent a form":         {sends, "Thank you. Order 7781", 1, OpDone, "7781", "An order may have been placed"},
		"a marked press, and no new number":      {press, "Your last order 5512", 1, OpDone, nil, "shows no order number"},
		"a marked press nobody knows the end of": {press, "", 0, OpUnknown, nil, "An order may have been placed"},
		"a press that sent nothing":              {browser.Step{Click: "c1"}, "Order 7781", 1, OpDone, nil, ""},
		"a marked press that didn't run":         {press, "Order 7781", 0, OpNotSent, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			res := toolResult("{}", false)
			res["structuredContent"] = map[string]any{"steps_run": c.ran, "page": browser.Page{Text: c.after}}
			got := saysOrder(res, []browser.Step{c.last}, before, c.state).(map[string]any)
			text := got["content"].([]map[string]string)[0]["text"]
			said, _ := got["structuredContent"].(map[string]any)["may_have_ordered"].(map[string]any)
			if said["order"] != c.number || c.words == "" && text != "{}" || !strings.Contains(text, c.words) {
				t.Errorf("it says %q, with %v", text, said)
			}
			if c.last.MayOrder != "" && strings.HasPrefix(c.words, "An order") && said["total"] != "15.00 EUR" {
				t.Errorf("without the page's total: %v", said)
			}
		})
	}
}
