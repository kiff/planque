package browserworker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// cartForm is a shop's plain cart form: what it hides, a figure to type and
// its button.
const cartForm = `<form action="/cart?from=pen" method="post"><input type="hidden" name="id" value="42"><input name="qty" value="1" aria-label="Quantity"><button name="add" value="1">Add to cart</button></form>`

// yes clicks label on html with the form the read gives it, after fills, as
// a call its person approved: named is what the call says it typed.
func (r *formRig) yes(t *testing.T, html, label string, fill map[string]string, named bool, change func(*browser.Step)) (browser.Page, error, []string) {
	t.Helper()
	ctx := context.Background()
	r.page.Store(html)
	p, err := r.sess.Open(ctx, "https://shop.example/p")
	if err != nil {
		t.Fatal(err)
	}
	said := &browser.FormYes{}
	for field, value := range fill {
		ref := ""
		for _, f := range p.Fields {
			if f.Label == field {
				ref = f.Ref
			}
		}
		if p, err = r.sess.Do(ctx, browser.Step{Fill: ref, Value: value}); err != nil || ref == "" {
			t.Fatalf("filling %q (%s): %v", field, ref, err)
		}
		if named {
			said.Named = append(said.Named, ref)
		}
	}
	c := find(p.Controls, label)
	if c == nil || c.Form == nil {
		t.Fatalf("no form for %q in %+v", label, p.Controls)
	}
	form, _ := c.Form.MarshalJSON()
	step := browser.Step{Click: c.Ref, Form: form, Yes: said}
	if change != nil {
		change(&step)
	}
	r.mu.Lock()
	r.got = nil
	r.mu.Unlock()
	after, err := r.sess.Do(ctx, step)
	time.Sleep(300 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	return after, err, append([]string(nil), r.got...)
}

// posts is what of got was sent.
func posts(got []string) []string {
	var out []string
	for _, g := range got {
		if strings.HasPrefix(g, "POST ") {
			out = append(out, g)
		}
	}
	return out
}

// One yes goes through both locks: the form's hold knows the very request,
// and the send fence lets that one on, once. Taking out either one turns
// this red: without the hold's word the fence holds the cart, and without
// the hold the page's changed form goes.
func TestAStepsFormGoesOnItsOneYes(t *testing.T) {
	r := newFormRig(t)
	p, err, got := r.yes(t, cartForm, "Add to cart", map[string]string{"Quantity": "2"}, true, nil)
	if err != nil {
		t.Fatalf("the approved step answered %v", err)
	}
	if want := "POST shop.example/cart?from=pen id=42&qty=2&add=1"; len(posts(got)) != 1 || posts(got)[0] != want {
		t.Fatalf("the shop got %q, want %q once", got, want)
	}
	if !strings.HasSuffix(p.URL, "/cart?from=pen") {
		t.Fatalf("the step ended at %s", p.URL)
	}
	// The yes was that request's alone: the same page's next send is held.
	if _, err := r.sess.sendsNow(t); err == nil {
		t.Fatal("a send after the yes left the browser")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(posts(r.got)) != 1 {
		t.Fatalf("the shop got %q after the yes was used", r.got)
	}
}

// sendsNow has the page itself send, with no act running.
func (s *session) sendsNow(t *testing.T) (string, error) {
	t.Helper()
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	err := s.c.call(context.Background(), s.sid, "Runtime.evaluate", map[string]any{"awaitPromise": true, "returnByValue": true,
		"expression": `fetch('/cart?from=pen',{method:'POST',body:'id=42&qty=2&add=1',headers:{'Content-Type':'application/x-www-form-urlencoded'}}).then(()=>'went',()=>'failed')`}, &ev)
	if err == nil && ev.Result.Value != "went" {
		err = errors.New(ev.Result.Value)
	}
	return ev.Result.Value, err
}

// What the yes doesn't cover sends nothing.
func TestAYesCoversItsOwnFormAlone(t *testing.T) {
	submit := func(js string) string {
		return cartForm + `<script>document.forms[0].addEventListener('submit', e => {` + js + `})</script>`
	}
	for name, c := range map[string]struct {
		html  string
		fill  map[string]string
		named bool
		step  func(*browser.Step)
	}{
		"no yes came with the step":                       {html: cartForm, step: func(s *browser.Step) { s.Yes = nil }},
		"an earlier call typed what this one doesn't say": {html: cartForm, fill: map[string]string{"Quantity": "9"}},
		"the page changes a hidden value at the submit":   {html: submit(`e.target.elements.id.value = '43'`)},
		"the page adds a field at the submit":             {html: submit(`const i = document.createElement('input'); i.name = 'tip'; i.value = '5'; e.target.append(i)`)},
		"the page changes the address's query":            {html: submit(`e.target.action = '/cart?from=ring'`)},
		"the page adds a value as the form is read":       {html: cartForm + `<script>document.forms[0].addEventListener('formdata', e => e.formData.append('tip', '5'))</script>`},
		"the page sends it by a script of its own":        {html: submit(`e.preventDefault(); fetch('/cart?from=pen', {method: 'POST', body: new URLSearchParams(new FormData(e.target))})`)},
		"the form goes to another site":                   {html: strings.Replace(cartForm, `"/cart?from=pen"`, `"https://other.example/cart"`, 1)},
		"the call names no field":                         {html: cartForm, step: func(s *browser.Step) { s.Form = []byte(`{"method":"post","action":"https://shop.example/cart"}`) }},
		"the call names the site alone":                   {html: cartForm, step: func(s *browser.Step) { s.Form = []byte(`{"host":"https://shop.example"}`) }},
		"a file goes with it":                             {html: strings.Replace(cartForm, `<button`, `<input type="file" name="f" aria-label="File"><button`, 1)},
		"a password goes with it":                         {html: strings.Replace(cartForm, `<button`, `<input type="password" name="p" aria-label="Password"><button`, 1)},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFormRig(t)
			_, err, got := r.yes(t, c.html, "Add to cart", c.fill, c.named, c.step)
			if err == nil || len(posts(got)) != 0 {
				t.Fatalf("the step answered %v, and the sites got %q", err, got)
			}
			var held *browser.HeldSendError
			if errors.As(err, &held) && !held.Stopped() {
				t.Errorf("nothing left the browser, and the step says that it may have: %v", err)
			}
		})
	}
}

// A shop's own counting script beside the form keeps nobody from the cart: it
// is held, and the step ends as the form's.
func TestAPagesOwnSendBesideTheFormIsHeldAndTheFormGoes(t *testing.T) {
	r := newFormRig(t)
	p, err, got := r.yes(t, cartForm+`<script>document.forms[0].addEventListener('submit', () => { fetch('/count', {method: 'POST', body: 'add', keepalive: true}) })</script>`, "Add to cart", nil, false, nil)
	if err != nil || len(posts(got)) != 1 || !strings.HasPrefix(posts(got)[0], "POST shop.example/cart?from=pen ") {
		t.Fatalf("the step answered %v, and the shop got %q", err, got)
	}
	if !strings.HasSuffix(p.URL, "/cart?from=pen") {
		t.Fatalf("the step ended at %s", p.URL)
	}
}

// A server that sends the form on, its method kept, sends nothing further: the
// yes was one request's, and the step says that something went.
func TestAYesEndsWithItsRequest(t *testing.T) {
	r := newFormRig(t)
	_, err, got := r.yes(t, strings.Replace(cartForm, "/cart?from=pen", "/on", 1), "Add to cart", nil, false, nil)
	var held *browser.HeldSendError
	if !errors.As(err, &held) || held.Stopped() || len(posts(got)) != 1 {
		t.Fatalf("the step answered %v, and the shop got %q", err, got)
	}
}

// What a field says it takes is a part of what the person was shown: one that
// the page makes a card's after the read is another field, and nothing goes.
func TestAFieldMadeACardsSinceTheReadSendsNothing(t *testing.T) {
	r := newFormRig(t)
	_, err, got := r.yes(t, cartForm, "Add to cart", nil, false, func(*browser.Step) {
		if err := r.sess.c.call(context.Background(), r.sess.sid, "Runtime.evaluate",
			map[string]any{"expression": `document.forms[0].elements.id.setAttribute('autocomplete', 'cc-number')`}, nil); err != nil {
			t.Fatal(err)
		}
	})
	if !mismatched(err) || len(posts(got)) != 0 {
		t.Fatalf("the step answered %v, and the shop got %q", err, got)
	}
}

// A form with a file in it is never held to its mark, a search's either: it's
// refused before the click, so the step can say that nothing was sent.
func TestAFormWithAFileIsNeverHeldToItsMark(t *testing.T) {
	r := newFormRig(t)
	_, err, got := r.click(t, `<form action="/find"><input name="q" value="tea" aria-label="Search"><input type="file" name="f" aria-label="File"><button>Search</button></form>`,
		"Search", `{"method":"get","action":"https://shop.example/find"}`)
	if !mismatched(err) || len(got) != 0 {
		t.Fatalf("the step answered %v, and the shop got %q", err, got)
	}
}
