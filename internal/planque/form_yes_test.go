package planque

import (
	"slices"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// Invariant: the hosted browser hears of a person's yes only for a form that their call itself named, with each name it sends
func TestAYesGoesWithTheFormTheCallNamed(t *testing.T) {
	const cart = "https://shop.example/cart-form"
	named := &browser.FormMark{Method: "post", Action: "https://shop.example/cart", Enctype: browser.FormMultipart, Fields: map[string]int{"id": 1, "qty": 1}}
	bare := &browser.FormMark{Method: "post", Action: "https://shop.example/cart"}
	for name, c := range map[string]struct {
		form     *browser.FormMark
		says     bool // the call names the form
		approval string
		contract int
		yes      bool
	}{
		"approved, and the call names it":    {named, true, "exc_cart", browser.FormYesContract, true},
		"approved, and the call is silent":   {named, false, "exc_cart", browser.FormYesContract, false},
		"nobody was asked":                   {named, true, "", browser.FormYesContract, false},
		"approved, with no name in its mark": {bare, true, "exc_cart", browser.FormYesContract, false},
		"approved, on an older worker":       {named, true, "exc_cart", browser.FormYesContract - 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			e.b.Contract = c.contract
			e.b.Pages = map[string]browser.Page{cart: {URL: cart, Title: "A pen",
				Fields:   []browser.Field{{Ref: "f1", Label: "Quantity", Value: "1"}},
				Controls: []browser.Control{{Ref: "c1", Label: "Add to cart", Submits: true, Form: c.form}}}}
			g := e.connect()
			out, sc := e.call(g, browseOpen, map[string]any{"url": cart})
			if code(sc) != "" {
				t.Fatalf("open: %s", out)
			}
			click := map[string]any{"click": "c1", "label": "Add to cart", "submits": true}
			if c.says {
				click["form"] = formOf(sc["page"].(map[string]any), "c1")
			}
			out, sc = e.callOn(g, "", c.approval, time.Now(), browseAct, map[string]any{"url": cart, "read": sc["read"],
				"steps": []map[string]any{{"fill": "f1", "value": "2", "label": "Quantity"}, click}})
			// The click is the stand-in's last step: it knows no such button.
			if len(e.b.Steps) != 2 {
				t.Fatalf("%d steps ran: %s", len(e.b.Steps), out)
			}
			if e.b.Steps[0].Step.Yes != nil {
				t.Error("the fill carries a yes")
			}
			yes := e.b.Steps[1].Step.Yes
			if (yes != nil) != c.yes || yes != nil && !slices.Equal(yes.Named, []string{"f1"}) {
				t.Errorf("the click carries %+v", yes)
			}
		})
	}
}
