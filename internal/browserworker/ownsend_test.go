package browserworker

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// A cart as a shop's script sends one: nothing in it that somebody typed.
const cartPage = `<div data-variant="8812" data-section="cart-drawer"></div><input type="hidden" name="form_type" value="product">
<input id="note" aria-label="Note"><input id="q" aria-label="Quantity" value="1">
<button onclick="SEND">Add to cart</button>`

const cartSend = `fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/x-www-form-urlencoded'}, body: BODY})`

func cart(send, body string) string {
	return strings.Replace(cartPage, "SEND", strings.ReplaceAll(send, "BODY", body), 1)
}

var alone = browser.FormMark{Host: "https://shop.example"}

// markFor is the mark of what cart sends at its click, after fill was typed.
func markFor(t *testing.T, r *fenceRig, html string, fill map[string]string) *browser.HeldSendError {
	t.Helper()
	ctx := context.Background()
	r.page.Store(html)
	p, err := r.sess.Open(ctx, "https://shop.example/p")
	if err != nil {
		t.Fatal(err)
	}
	for label, value := range fill {
		ref := ""
		for _, f := range p.Fields {
			if f.Label == label {
				ref = f.Ref
			}
		}
		if ref == "" {
			t.Fatalf("no field %q: %+v", label, p.Fields)
		}
		if p, err = r.sess.Do(ctx, browser.Step{Fill: ref, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range p.Controls {
		if c.Label == "Add to cart" {
			_, err = r.sess.Do(ctx, browser.Step{Click: c.Ref})
			held := heldBy(t, err)
			if held.Hold == "" || held.Mark == nil {
				t.Fatalf("nothing was kept: %+v", held)
			}
			return held
		}
	}
	t.Fatalf("no cart button: %+v", p.Controls)
	return nil
}

// What a page's script sends is said whole, each name with its count, where
// every value is a quantity or stood in the page's own markup.
func TestAScriptsCartHasItsWholeMark(t *testing.T) {
	for name, tc := range map[string]struct {
		send, enctype string
		fields        map[string]int
	}{
		"urlencoded": {cart(cartSend, `'id=8812&quantity=2&form_type=product&sections=cart-drawer&note='`), browser.FormURLEncoded,
			map[string]int{"id": 1, "quantity": 1, "form_type": 1, "sections": 1, "note": 1}},
		"in parts": {cart(`const d = new FormData(); d.append('id', '8812'); d.append('quantity', '1'); fetch('/submit', {method: 'POST', body: d})`, ""), browser.FormMultipart,
			map[string]int{"id": 1, "quantity": 1}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHoldRig(t)
			got := markFor(t, r, tc.send, nil)
			want := browser.FormMark{Method: "post", Action: "https://shop.example/submit", Enctype: tc.enctype, Fields: tc.fields}
			if !reflect.DeepEqual(*got.Mark, want) {
				t.Fatalf("the mark is %+v, not %+v", *got.Mark, want)
			}
			if a := r.arrivedNow(); len(a) != 0 {
				t.Fatalf("it reached the shop: %q", a)
			}
			if _, err := r.sess.Release(context.Background(), got.Hold, got.Digest); err != nil {
				t.Fatal(err)
			}
			if a := r.waitArrived(1); len(a) != 1 {
				t.Fatalf("%d requests went: %q", len(a), a)
			}
		})
	}
}

// Anything that nobody accounts for leaves the site alone in the mark, and its
// person is asked.
func TestAScriptsRequestIsItsSiteAloneWhereAValueIsntKnown(t *testing.T) {
	body := `'id=8812&quantity=2'`
	for name, tc := range map[string]struct {
		html string
		fill map[string]string
	}{
		"a value of the script's own": {cart(cartSend, `'id=8812&visitor=a81f77c2'`), nil},
		"a typed text":                {cart(cartSend, `'id=8812&note=' + document.getElementById('note').value`), map[string]string{"Note": "Leave it with Ana"}},
		"a typed text that isn't in it, since a read may have carried it": {cart(cartSend, body), map[string]string{"Note": "Leave it with Ana"}},
		"a typed text that the page wrote into its markup at the click":   {cart(`this.dataset.n = document.getElementById('note').value; `+cartSend, `'id=8812&note=' + this.dataset.n`), map[string]string{"Note": "Leave it with Ana"}},
		"a value that the script wrote into the markup at the click":      {cart(`this.dataset.n = 'a81f77c2'; `+cartSend, `'id=8812&note=' + this.dataset.n`), nil},
		"what stood in a field somebody types in":                         {strings.Replace(cart(cartSend, `'id=8812&note=' + document.getElementById('note').value`), `aria-label="Note"`, `aria-label="Note" value="12 Main Street"`, 1), nil},
		"a value in the address":                                          {cart(strings.Replace(cartSend, "/submit", "/submit?visitor=a81f77c2", 1), body), nil},
		"JSON":                                                            {cart(`fetch('/submit', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({id: 8812, quantity: 1})})`, ""), nil},
		"another method":                                                  {cart(strings.Replace(cartSend, "'POST'", "'PUT'", 1), body), nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := markFor(t, newHoldRig(t), tc.html, tc.fill); !reflect.DeepEqual(*got.Mark, alone) {
				t.Fatalf("the mark is %+v", *got.Mark)
			}
		})
	}
}

// A field says the name that a request says its value under, as the markup has
// it: planque holds each quantity to its own field by it.
func TestAFieldSaysItsNameInTheMarkup(t *testing.T) {
	r := newHoldRig(t)
	r.page.Store(`<input name="qty" aria-label="Quantity" value="1"><select name="items[0][size]" aria-label="Size"><option>M</select><input id="note" aria-label="Note">`)
	p, err := r.sess.Open(context.Background(), "https://shop.example/p")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range p.Fields {
		got[f.Label] = f.Name
	}
	if want := map[string]string{"Quantity": "qty", "Size": "items[0][size]", "Note": ""}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the names are %q, not %q", got, want)
	}
}

// A quantity that a step typed is known as one.
func TestAQuantityThatWasTypedIsKnown(t *testing.T) {
	r := newHoldRig(t)
	got := markFor(t, r, cart(cartSend, `'id=8812&quantity=' + document.getElementById('q').value`), map[string]string{"Quantity": "3"})
	if got.Mark.HostOnly() {
		t.Fatalf("the mark is %+v", *got.Mark)
	}
}

// Of two requests of one click the one that was said goes, and the other is
// failed.
func TestASecondRequestOfTheClickNeverGoes(t *testing.T) {
	r := newHoldRig(t)
	got := markFor(t, r, cart(cartSend+`; fetch('/submit?second=1', {method: 'POST', body: 'id=8812', headers: {'Content-Type': 'application/x-www-form-urlencoded'}}).catch(() => 0)`, `'id=8812&quantity=1'`), nil)
	if _, err := r.sess.Release(context.Background(), got.Hold, got.Digest); err != nil {
		t.Fatal(err)
	}
	r.waitArrived(1)
	time.Sleep(500 * time.Millisecond)
	// The browser tells of the two in either order: the one that goes is the
	// one that the mark is of.
	want := "/submit id=8812&quantity=1"
	if got.Mark.Fields["quantity"] == 0 {
		want = "/submit?second=1 id=8812"
	}
	if a := r.arrivedNow(); len(a) != 1 || !strings.HasSuffix(a[0], want) {
		t.Fatalf("what went: %q", a)
	}
}

// A text typed on an earlier page stays what somebody typed, also where the
// next page has it in its own markup.
func TestATextTypedOnAnEarlierPageIsntThePagesOwn(t *testing.T) {
	r := newHoldRig(t)
	markFor(t, r, cart(cartSend, `'id=8812'`), map[string]string{"Note": "12 Main Street"})
	got := markFor(t, r, `<p data-to="12 Main Street, Springfield"></p>`+cart(cartSend, `'id=8812&to=12+Main+Street%2C+Springfield'`), nil)
	if !reflect.DeepEqual(*got.Mark, alone) {
		t.Fatalf("the mark is %+v", *got.Mark)
	}
}

// The browser writes a new boundary each time, and a late yes compares two
// requests: the same form in parts has one digest, and another value, name,
// order or header has another.
func TestABodyInPartsHasOneDigest(t *testing.T) {
	sum := func(bound string, parts ...string) string {
		body := ""
		for _, p := range parts {
			body += "--" + bound + "\r\n" + p + "\r\n"
		}
		return bodySum(map[string]string{"Content-Type": "multipart/form-data; boundary=" + bound}, []byte(body+"--"+bound+"--\r\n"))
	}
	const id, qty = "Content-Disposition: form-data; name=\"id\"\r\n\r\n7", "Content-Disposition: form-data; name=\"qty\"\r\n\r\n2"
	want := sum("one", id, qty)
	if got := sum("two", id, qty); got != want {
		t.Error("another boundary gave another digest")
	}
	for name, parts := range map[string][]string{
		"another value":  {id, qty + "0"},
		"another order":  {qty, id},
		"a part more":    {id, qty, qty},
		"a part less":    {id},
		"another header": {id, "Content-Type: text/plain\r\n" + qty},
	} {
		if sum("one", parts...) == want {
			t.Errorf("%s has the same digest", name)
		}
	}
}
