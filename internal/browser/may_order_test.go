package browser

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

// Two address pages of shops that share nothing: one shows its summary and a
// total beside the address, one shows none and posts to an address that says order.
func addressPages() map[string]Page {
	return map[string]Page{
		"a summary and a total beside the address": {
			URL: "https://pens.example/delivery", Checkout: &Checkout{Total: "15.00", Currency: "EUR"},
			Fields:   []Field{{Ref: "f1", Label: "Address", Kind: "text", Personal: true}},
			Controls: []Control{{Ref: "c1", Label: "Continue", Submits: true}, {Ref: "c2", Label: "Search", Submits: true}},
			Links:    []Link{{Ref: "l1", Label: "Terms", URL: "https://pens.example/terms"}},
		},
		"no total, and a form that goes to /order": {
			URL: "https://lampes.example/commande/adresse", Text: "Votre adresse",
			Fields:   []Field{{Ref: "f1", Label: "Adresse", Kind: "text", Personal: true}},
			Controls: []Control{{Ref: "c1", Label: "Continuer", Submits: true, PlacesOrder: true, OrderWords: true}, {Ref: "c2", Label: "Rechercher", Submits: true}},
			Links:    []Link{{Ref: "l1", Label: "CGV", URL: "https://lampes.example/cgv"}},
		},
	}
}

// Invariant: a word or a total alone refuses no press; the press says so, with the page's total, and its person is asked
func TestAWordOrATotalAloneAsksAndRefusesNothing(t *testing.T) {
	says := map[string]string{"a summary and a total beside the address": "15.00 EUR", "no total, and a form that goes to /order": NoTotal}
	for name, p := range addressPages() {
		t.Run(name, func(t *testing.T) {
			label := p.Controls[0].Label
			press := Step{Click: "c1", Label: label, Submits: true}
			if code, why := Refuse(p, press); code != "" {
				t.Fatalf("refused: %s %s", code, why)
			}
			if code, _ := Matches(p, press); code != CodeMayOrder {
				t.Errorf("a press that doesn't say it may order: %q", code)
			}
			press.MayOrder = says[name]
			if code, why := Matches(p, press); code != "" {
				t.Errorf("a press that says what the page shows: %s %s", code, why)
			}
			press.MayOrder = "1.00 EUR"
			if code, _ := Matches(p, press); code != CodeMayOrder {
				t.Errorf("a press that says another total: %q", code)
			}
			if got := Shown(p, 0).Controls[0].MayOrder; got != says[name] || Mask(p, 0).Controls[0].MayOrder != "" {
				t.Errorf("the read says %q", got)
			}
			// Enter in the form's field presses its submit.
			if got := MayOrder(p, Step{Press: "f1", Key: "Enter"}); got != says[name] {
				t.Errorf("Enter says %q", got)
			}
			if got := MayOrder(p, Step{Fill: "f1", Value: "4 quai\n", Keys: true}); got != says[name] {
				t.Errorf("a line break typed key by key says %q", got)
			}
			if got := MayOrder(p, Step{Fill: "f1", Value: "4 quai"}); got != "" {
				t.Errorf("a plain fill says %q", got)
			}
		})
	}
	// With no total, only the press that's marked asks.
	p := addressPages()["no total, and a form that goes to /order"]
	if got := MayOrder(p, Step{Click: "c2"}) + MayOrder(p, Step{Click: "l1"}); got != "" {
		t.Errorf("a search and a link beside it say %q", got)
	}
	if code, _ := Matches(p, Step{Click: "c2", Label: "Rechercher", Submits: true, MayOrder: NoTotal}); code != CodeLabelMismatch {
		t.Errorf("a press that can't order says that it may: %q", code)
	}
	// A one-tap buy that a word alone marks, in any of the languages.
	for _, label := range []string{"Buy now", "Kaufen", "Comprar", "Acheter", "Acquista ora", "Koop nu", "Comprar agora", "Commander", "Bestellen", "Pagar"} {
		one := Page{Controls: []Control{{Ref: "c1", Label: label}}, Links: []Link{{Ref: "l1", Label: label, URL: "https://shop.example/#"}}}
		for _, ref := range []string{"c1", "l1"} {
			if code, _ := Refuse(one, Step{Click: ref}); code != "" || MayOrder(one, Step{Click: ref}) != NoTotal {
				t.Errorf("one tap on %q (%s): refused %q, says %q", label, ref, code, MayOrder(one, Step{Click: ref}))
			}
		}
	}
}

// Invariant: each fact that a page pays refuses the press by itself, on either page
func TestAFactRefusesThePress(t *testing.T) {
	for name, fact := range map[string]func(*Page){
		"a card field":                          func(p *Page) { p.Fields = append(p.Fields, Field{Ref: "f9", Label: "Card", Kind: "card"}) },
		"a payment provider's frame":            func(p *Page) { p.PaymentFrame = true },
		"the page's own data, or its button":    func(p *Page) { p.Controls[0].PlacesOrder, p.Controls[0].OrderWords = true, false },
		"a saved card beside a total or a word": func(p *Page) { p.Text += " Visa •••• 4242" },
	} {
		for page, p := range addressPages() {
			fact(&p)
			for _, st := range []Step{{Click: "c1"}, {Press: "f1", Key: "Enter"}, {Fill: "f1", Value: "x\n", Keys: true}} {
				if code, _ := Refuse(p, st); code != CodePaymentStep {
					t.Errorf("%s, %s, %+v: %q", name, page, st, code)
				}
			}
		}
	}
	// A saved card with neither a total nor a word: a submit asks, and a link goes.
	account := Page{Text: "Visa •••• 4242", Controls: []Control{{Ref: "c1", Label: "Weiter", Submits: true}}, Links: []Link{{Ref: "l1", Label: "Help", URL: "https://shop.example/help"}}}
	if code, _ := Refuse(account, Step{Click: "c1"}); code != "" || MayOrder(account, Step{Click: "c1"}) != NoTotal || MayOrder(account, Step{Click: "l1"}) != "" {
		t.Errorf("beside a saved card: refused %q, says %q, the link says %q", code, MayOrder(account, Step{Click: "c1"}), MayOrder(account, Step{Click: "l1"}))
	}
}

// Invariant: where a saved way to pay is what asks, the read and the step say so
func TestASavedWayToPayIsSaidInTheStep(t *testing.T) {
	p := Page{Text: "Visa •••• 4242", Controls: []Control{{Ref: "c1", Label: "Weiter", Submits: true}}, Links: []Link{{Ref: "l1", Label: "Help", URL: "https://shop.example/help"}}}
	if c := Shown(p, 0).Controls[0]; c.MayOrder != NoTotal || !c.SavedWay {
		t.Errorf("the read says %+v", c)
	}
	st := Step{Click: "c1", Label: "Weiter", Submits: true, MayOrder: NoTotal}
	if code, why := Matches(p, st); code != CodeMayOrder || !strings.Contains(why, "saved_way_to_pay: true") {
		t.Errorf("a step without it: %q (%s)", code, why)
	}
	st.SavedWay = true
	if code, why := Matches(p, st); code != "" {
		t.Errorf("a step with it: %s %s", code, why)
	}
	p.Text = "Nothing saved"
	if code, _ := Matches(p, st); code != CodeLabelMismatch {
		t.Errorf("a step that says it where the page doesn't: %q", code)
	}
	if err := (Step{Click: "c1", SavedWay: true}).Check(); err == nil {
		t.Error("saved_way_to_pay alone was taken")
	}
}

func TestAnOrdersNumberHasADigit(t *testing.T) {
	for text, want := range map[string]string{
		"Thank you. Order number: A-1043": "A-1043", "Bestellung 88123 ist eingegangen": "88123",
		"Order details and order history": "", "Your order status. Order 7781": "7781", "": "",
	} {
		if got := OrderRef(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// Invariant: where a browser can't tell a word from a fact, a word or a total anywhere on the page still refuses each press, and a page with neither refuses none
func TestAnOlderBrowserKeepsTheStricterRule(t *testing.T) {
	page := func(change func(*Page)) Page {
		p := Page{Text: "Your address", Fields: []Field{{Ref: "f1", Label: "City"}}, Controls: []Control{{Ref: "c1", Label: "Weiter", Submits: true}, {Ref: "c2", Label: "Hilfe"}},
			Links: []Link{{Ref: "l1", Label: "Back", URL: "https://shop.example/cart"}}}
		change(&p)
		return p
	}
	presses := []Step{{Click: "c1"}, {Click: "c2"}, {Click: "l1"}, {Press: "f1", Key: "Enter"}}
	for name, c := range map[string]struct {
		change func(*Page)
		pays   bool
	}{
		"neither":                       {func(*Page) {}, false},
		"a total":                       {func(p *Page) { p.Checkout = &Checkout{Total: "15.00", Currency: "EUR"} }, true},
		"a word on another control":     {func(p *Page) { p.Controls[1].PlacesOrder = true }, true},
		"a card's frame":                {func(p *Page) { p.PaymentFrame = true }, true},
		"a saved way to pay, as before": {func(p *Page) { p.Text = "Visa •••• 4242" }, false},
	} {
		for _, st := range presses {
			if got := MayPay(page(c.change), st); got != c.pays {
				t.Errorf("%s, %s%s: refused %v, want %v", name, st.Click, st.Press, got, c.pays)
			}
		}
		if MayPay(page(c.change), Step{Fill: "f1", Value: "Paris"}) {
			t.Errorf("%s: a fill was refused", name)
		}
	}
}

// Invariant: what a read says of a press that may place an order is one of the values that KIFF has a sentence for
// (its contract/testdata/may_place_an_order.json, vendored byte for byte), in KIFF's shape, and each of them comes from a page
func TestEachValueOfAnOrdersPressIsOneKIFFWords(t *testing.T) {
	raw, err := os.ReadFile("testdata/may-place-an-order.json")
	if err != nil {
		t.Fatal(err)
	}
	var worded []map[string]any
	if err := json.Unmarshal(raw, &worded); err != nil || len(worded) == 0 {
		t.Fatal(err, worded)
	}
	left := map[string]bool{}
	for _, w := range worded {
		left[fmt.Sprint(w)] = true
	}
	press := Control{Ref: "c1", Label: "Weiter", Submits: true}
	word := press
	word.PlacesOrder, word.OrderWords = true, true
	for name, p := range map[string]Page{
		"a total":                      {Controls: []Control{press}, Checkout: &Checkout{Total: "15.00", Currency: "EUR"}},
		"a total and a word":           {Controls: []Control{word}, Checkout: &Checkout{Total: "15.00", Currency: "EUR"}},
		"a total in no currency":       {Controls: []Control{press}, Checkout: &Checkout{Total: "15.00"}},
		"a checkout with no total":     {Controls: []Control{press}, Checkout: &Checkout{Currency: "EUR"}},
		"a word alone":                 {Controls: []Control{word}},
		"a saved way to pay, no total": {Controls: []Control{press}, Text: "Visa •••• 4242"},
	} {
		c := Shown(p, 0).Controls[0]
		step := map[string]any{"may_place_an_order": c.MayOrder}
		if c.SavedWay {
			step["saved_way_to_pay"] = true
		}
		said := false
		for _, w := range worded {
			said = said || reflect.DeepEqual(w, step)
		}
		if !said {
			t.Errorf("%s: KIFF has no sentence for %v", name, step)
		}
		delete(left, fmt.Sprint(step))
	}
	if len(left) > 0 {
		t.Errorf("KIFF words what no page here says: %v", left)
	}
}
