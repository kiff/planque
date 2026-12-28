package planque

import (
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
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

// Invariant: a press that may place an order and ends on a page nobody may read is said as one that may have placed it
func TestAnOrderPressThatLeavesTheSitesIsSaid(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	p := e.b.PageOf(fakes.Leaving)
	for i := range p.Links {
		p.Links[i].Label = "Buy now"
	}
	e.b.Pages = map[string]browser.Page{fakes.Leaving: p}
	out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.Leaving})
	link := sc["page"].(map[string]any)["links"].([]any)[0].(map[string]any)
	if link["may_place_an_order"] != browser.NoTotal {
		t.Fatalf("the read doesn't say what the press may do: %s", out)
	}
	args := map[string]any{"url": fakes.Leaving, "read": sc["read"], "steps": []map[string]any{
		{"click": link["ref"], "label": "Buy now", "to": "other.example", "may_place_an_order": browser.NoTotal}}}
	if out, sc := e.call(g, browseAct, args); code(sc) != browser.CodeMayOrder || e.b.Sent() != 0 {
		t.Fatalf("with nobody's yes: %s, %d steps", out, e.b.Sent())
	}
	out, sc = e.callOn(g, "", "exc_buy", time.Now(), browseAct, args)
	if code(sc) != browser.CodeSiteNotListed || sc["may_have_ordered"] == nil || !strings.Contains(out, "An order may have been placed") {
		t.Fatalf("after it left the sites: %s %v", out, sc)
	}
}

// Invariant: with people's browser as it is now, a new planque does what it does today: a press that a total or a word marks is refused, with a yes or without, and no read or refusal speaks of an order's yes
func TestAnOlderBrowserMeetsTodaysRule(t *testing.T) {
	for name, page := range map[string]struct{ url, ref string }{
		"a page with a total": {fakes.ShopCheckoutFR, "icon"}, "a word on a product's page": {fakes.ShopItemDE, "kaufen"},
	} {
		for age, contract := range map[string]int{"older": browser.OrderFactsContract - 1, "as new as planque": 0} {
			t.Run(name+", "+age, func(t *testing.T) {
				e := newBrowserEnv(t)
				g := e.connect()
				e.b.Contract = contract
				out, sc := e.call(g, browseOpen, map[string]any{"url": page.url})
				if says := strings.Contains(out, "may_place_an_order"); says != (contract == 0) {
					t.Errorf("the read speaks of an order's yes: %v", says)
				}
				step := map[string]any{"click": page.ref}
				if out, sc := e.call(g, browseAct, map[string]any{"url": page.url, "read": sc["read"], "steps": []map[string]any{step}}); contract != 0 && (code(sc) != browser.CodePaymentStep || strings.Contains(out, "may_place_an_order")) || contract == 0 && code(sc) != browser.CodeMayOrder {
					t.Errorf("a press: %s", out)
				}
				step["may_place_an_order"] = browser.NoTotal
				if contract != 0 {
					if _, sc := e.callOn(g, "", "exc_buy", time.Now(), browseAct, map[string]any{"url": page.url, "read": sc["read"], "steps": []map[string]any{step}}); code(sc) != browser.CodePaymentStep {
						t.Errorf("a press with a yes: %v", sc)
					}
				}
				if e.b.Sent() != 0 || len(e.b.Orders) != 0 {
					t.Errorf("%d steps ran, orders %v", e.b.Sent(), e.b.Orders)
				}
			})
		}
	}
}
