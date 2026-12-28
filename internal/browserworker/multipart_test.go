package browserworker

import (
	"errors"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// partsForm is cartForm sent in parts, as many shops send theirs, with a name
// and a value that a part's header and body have to carry whole.
var partsForm = strings.NewReplacer(`method="post"`, `method="post" enctype="multipart/form-data"`,
	`<button`, `<input type="hidden" name='prop["größe"]' value="中 &amp; ü"><textarea name="note" aria-label="Note">a
b</textarea><button`).Replace(cartForm)

// unbound is a multipart body with its boundary, new at each send, as B.
func unbound(body string) string {
	first, _, _ := strings.Cut(body, "\r\n")
	return strings.ReplaceAll(body, strings.TrimPrefix(first, "--"), "B")
}

// A form sent in parts goes on its one yes, byte for byte as the read found
// it.
func TestAFormInPartsGoesOnItsOneYes(t *testing.T) {
	r := newFormRig(t)
	p, err, got := r.yes(t, partsForm, "Add to cart", map[string]string{"Quantity": "2"}, true, nil)
	if err != nil {
		t.Fatalf("the approved step answered %v", err)
	}
	part := func(name, value string) string {
		return "--B\r\nContent-Disposition: form-data; name=\"" + name + "\"\r\n\r\n" + value + "\r\n"
	}
	want := part("id", "42") + part("qty", "2") + part("prop[%22größe%22]", "中 & ü") + part("note", "a\r\nb") + part("add", "1") + "--B--"
	if len(posts(got)) != 1 {
		t.Fatalf("the shop got %q", got)
	}
	body, ok := strings.CutPrefix(posts(got)[0], "POST shop.example/cart?from=pen ")
	if !ok || unbound(body) != want {
		t.Fatalf("the shop got %q\nwant %q", body, want)
	}
	if !strings.HasSuffix(p.URL, "/cart?from=pen") {
		t.Fatalf("the step ended at %s", p.URL)
	}
}

// What the page does to a form in parts after the read sends nothing.
func TestAFormInPartsIsHeldToItsRead(t *testing.T) {
	submit := func(js string) string {
		return partsForm + `<script>document.forms[0].addEventListener('submit', e => {` + js + `})</script>`
	}
	for name, c := range map[string]struct {
		html string
		step func(*browser.Step)
	}{
		"no yes came with the step":                  {html: partsForm, step: func(s *browser.Step) { s.Yes = nil }},
		"the page changes a hidden value":            {html: submit(`e.target.elements.id.value = '43'`)},
		"the page adds a field":                      {html: submit(`const i = document.createElement('input'); i.name = 'tip'; i.value = '5'; e.target.append(i)`)},
		"the page adds a value as the form is read":  {html: partsForm + `<script>document.forms[0].addEventListener('formdata', e => e.formData.append('tip', '5'))</script>`},
		"the page puts another value in at the read": {html: partsForm + `<script>document.forms[0].addEventListener('formdata', e => e.formData.set('id', '43'))</script>`},
		"the page adds a file as the form is read":   {html: partsForm + `<script>document.forms[0].addEventListener('formdata', e => e.formData.set('id', new File(['42'], 'f')))</script>`},
		"the page sends it another way":              {html: submit(`e.target.enctype = 'application/x-www-form-urlencoded'`)},
		"a file goes with it":                        {html: strings.Replace(partsForm, `<button`, `<input type="file" name="f" aria-label="File"><button`, 1)},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFormRig(t)
			_, err, got := r.yes(t, c.html, "Add to cart", nil, false, c.step)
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

// The names of a body in parts are read from the request itself, and one with
// a file, or cut short, isn't read.
func TestTheNamesOfABodyInParts(t *testing.T) {
	body := multipartBody([][2]string{{"id", "42"}, {`a"b`, "x"}, {"id", "43"}}, "B")
	names, ok := multipartNames(body, "B")
	if !ok || names["id"] != 2 || names[`a"b`] != 1 || len(names) != 2 {
		t.Errorf("names %v, %t", names, ok)
	}
	for _, bad := range []string{
		strings.TrimSuffix(body, "--B--\r\n"),
		strings.Replace(body, `name="id"`, `name="id"; filename="f"`, 1),
		"",
	} {
		if names, ok := multipartNames(bad, "B"); ok {
			t.Errorf("%q was read as %v", bad, names)
		}
	}
}
