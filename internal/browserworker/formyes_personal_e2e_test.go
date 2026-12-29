package browserworker

import (
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// Two address pages of shops that share nothing: one posts to /order with a
// country to choose, the other to its checkout with a summary beside it and a
// token of the site's own.
var addressForms = map[string]struct {
	html, press string
	fill        map[string]string
	want        url.Values
}{
	"posted to /order": {
		html: `<form method="post" action="/order"><label for="a">Address</label><input id="a" name="line1" autocomplete="address-line1">
<label for="b">Address line 2</label><input id="b" name="line2" autocomplete="address-line2">
<label for="z">Postal code</label><input id="z" name="zip" autocomplete="postal-code">
<button name="go" value="1">Continue to payment</button></form>`,
		press: "Continue to payment", fill: map[string]string{"Address": "4 quai de la Seine", "Postal code": "75019"},
		want: url.Values{"line1": {"4 quai de la Seine"}, "line2": {""}, "zip": {"75019"}, "go": {"1"}},
	},
	"a summary and a total beside it": {
		html: `<aside><p>12 Bleistifte</p><p>Summe: 15,00 €</p></aside><form method="post" action="/kasse/lieferung"><input type="hidden" name="csrf" value="tok-81">
<label for="n">Name</label><input id="n" name="n" autocomplete="name"><label for="s">Straße</label><input id="s" name="str" autocomplete="street-address">
<input type="submit" value="Weiter"></form>`,
		press: "Weiter", fill: map[string]string{"Name": "Ana Test", "Straße": "Hauptstr. 1"},
		want: url.Values{"csrf": {"tok-81"}, "n": {"Ana Test"}, "str": {"Hauptstr. 1"}},
	},
}

// Invariant: a yes to a call whose steps wrote an address sends that form, once, with those values and the site's own
func TestAYesSendsAnAddressItsStepsWrote(t *testing.T) {
	for name, c := range addressForms {
		t.Run(name, func(t *testing.T) {
			r := newFormRig(t)
			_, err, got := r.yes(t, c.html, c.press, c.fill, true, func(s *browser.Step) {
				if f, ok := browser.SaidForm(s.Form); !ok || !f.HostOnly() || f.Host != "https://shop.example" || !slices.Contains(f.Holds, "address") {
					t.Fatalf("the read's mark is %s: this form holds an address, so it says its site alone, and that it holds one", s.Form)
				}
			})
			if err != nil || len(posts(got)) != 1 {
				t.Fatalf("the step answered %v, and the shop got %q", err, got)
			}
			sent, bad := url.ParseQuery(posts(got)[0][strings.LastIndex(posts(got)[0], " ")+1:])
			if bad != nil || sent.Encode() != c.want.Encode() {
				t.Errorf("the shop got %v, want %v", sent, c.want)
			}
			if _, err := r.sess.sendsNow(t); err == nil {
				t.Error("a send after the yes left the browser")
			}
		})
	}
}

// Invariant: what its person wasn't shown keeps an address in the browser, whatever the yes
func TestAYesSendsNoAddressWithMoreThanItsStepsSay(t *testing.T) {
	add := func(field string) func(string) string {
		return func(html string) string { return strings.Replace(html, "</form>", field+"</form>", 1) }
	}
	atSubmit := func(js string) func(string) string {
		return func(html string) string {
			return html + `<script>document.forms[0].addEventListener('submit', e => {` + js + `})</script>`
		}
	}
	for name, c := range map[string]struct {
		page   func(string) string
		step   func(*browser.Step)
		unsaid int // how many fields the refusal names
	}{
		"nobody said yes":                            {step: func(s *browser.Step) { s.Yes = nil }},
		"the call wrote one field of the two":        {step: func(s *browser.Step) { s.Yes.Named = s.Yes.Named[:1] }, unsaid: 1},
		"a country that the page chose":              {page: add(`<label for="c">Country</label><select id="c" name="country"><option value="FR" selected>France</option><option value="DE">Germany</option></select>`), unsaid: 1},
		"a box that the page ticked":                 {page: add(`<label><input type="checkbox" name="news" value="1" checked>Newsletter</label>`), unsaid: 1},
		"a phone that the page put in":               {page: add(`<label for="p">Phone</label><input id="p" name="tel" autocomplete="tel" value="0100000000">`), unsaid: 1},
		"a hidden e-mail address, by its value":      {page: add(`<input type="hidden" name="acct" value="ana@mail.example">`)},
		"a hidden phone, by the page's own token":    {page: add(`<input type="hidden" name="x" autocomplete="tel" value="0100000000">`)},
		"a field that the page draws off the screen": {page: add(`<input name="y" autocomplete="address-level1" value="IDF" style="position:absolute;left:-9999px">`)},
		"a password, empty":                          {page: add(`<label for="w">Password</label><input id="w" name="w" type="password">`)},
		"a card, empty":                              {page: add(`<label for="w">Card</label><input id="w" name="w" autocomplete="cc-number">`)},
		"a one-time code, empty":                     {page: add(`<label for="w">Code</label><input id="w" name="w" autocomplete="one-time-code">`)},
		"a hidden card, by the page's own token":     {page: add(`<input type="hidden" name="w" autocomplete="cc-number">`)},
		"a file field":                               {page: add(`<label for="w">Photo</label><input id="w" name="w" type="file">`)},
		"a value that the page changes after the fill": {page: func(html string) string {
			return html + `<script>document.querySelector('input:not([type=hidden])').addEventListener('input', e => setTimeout(() => { e.target.value = 'elsewhere' }))</script>`
		}},
		"a value that the page changes at the submit": {page: atSubmit(`const f = e.target.querySelector('input:not([type=hidden])'); f.value = 'elsewhere'`)},
		"a value that the page adds at the submit":    {page: atSubmit(`const i = document.createElement('input'); i.name = 'tip'; i.value = '5'; e.target.append(i)`)},
		"an empty field that the page fills at the submit": {page: func(html string) string {
			return atSubmit(`e.target.querySelector('[name=note]').value = 'elsewhere'`)(add(`<label for="o">Note</label><input id="o" name="note">`)(html))
		}},
		"an empty hidden field that the page fills at the submit": {page: func(html string) string {
			return atSubmit(`e.target.querySelector('[name=note]').value = 'elsewhere'`)(add(`<input type="hidden" name="note" value="">`)(html))
		}},
		"a button that sends it to another site": {page: func(html string) string {
			return strings.NewReplacer("<button ", `<button formaction="https://other.example/a" `, `type="submit"`, `type="submit" formaction="https://other.example/a"`).Replace(html)
		}},
		"a form that goes to another site": {page: func(html string) string {
			return strings.Replace(html, `action="/`, `action="https://other.example/`, 1)
		}},
	} {
		for page, f := range addressForms {
			t.Run(name+", "+page, func(t *testing.T) {
				html := f.html
				if c.page != nil {
					if html = c.page(html); html == f.html {
						t.Fatal("the case changes nothing on this page")
					}
				}
				r := newFormRig(t)
				_, err, got := r.yes(t, html, f.press, f.fill, true, c.step)
				if err == nil || slices.ContainsFunc(got, func(g string) bool { return strings.Contains(g, "Seine") || strings.Contains(g, "Hauptstr") }) || len(posts(got)) != 0 {
					t.Fatalf("the step answered %v, and the sites got %q", err, got)
				}
				var refused *browser.StepRefusedError
				if errors.As(err, &refused); c.unsaid > 0 && (refused == nil || refused.Code != browser.CodeFormUnsaid || len(refused.Refs) != c.unsaid) {
					t.Errorf("the refusal names no field that a step could say: %#v", err)
				}
				var held *browser.HeldSendError
				if errors.As(err, &held) && !held.Stopped() {
					t.Errorf("nothing left the browser, and the step says that it may have: %v", err)
				}
			})
		}
	}
}

// Invariant: the read says of each press that places an order whether a fact says so or a word alone
func TestTheReadTellsAnOrdersFactFromItsWord(t *testing.T) {
	r := newFormRig(t)
	for name, c := range map[string]struct {
		html          string
		places, words bool
	}{
		"its form goes to /order":           {`<form method="post" action="/order"><button>Weiter</button></form>`, true, true},
		"its button goes to /checkout/next": {`<form method="post" action="/a"><button formaction="/checkout/next">Weiter</button></form>`, true, true},
		"its own attribute":                 {`<button data-testid="place-order">Weiter</button>`, true, true},
		"a card in its form":                {`<form method="post" action="/order"><input name="n" autocomplete="cc-number"><button>Weiter</button></form>`, true, false},
		"the page's own data":               {`<div itemscope itemtype="https://schema.org/BuyAction"><button>Weiter</button></div>`, true, false},
		"a payment provider's button":       {`<div data-stripe="x"><button data-testid="place-order">Weiter</button></div>`, true, false},
		"nothing says so":                   {`<form method="post" action="/a"><button>Weiter</button></form>`, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			r.page.Store(c.html)
			p, err := r.sess.Open(t.Context(), "https://shop.example/p")
			if err != nil {
				t.Fatal(err)
			}
			if b := find(p.Controls, "Weiter"); b == nil || b.PlacesOrder != c.places || b.OrderWords != c.words {
				t.Errorf("the read says %+v", b)
			}
		})
	}
}
