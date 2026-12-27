package browserworker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// Invariant: what a press sends is said as one digest of its address and all its fields, the ones the page hides included; anything it would send that changes changes it, what another form sends doesn't, and none of it leaves the worker
func TestAPressSaysAllItSends(t *testing.T) {
	r := newFormRig(t)
	read := func(t *testing.T, path, html string) browser.Page {
		t.Helper()
		r.page.Store(html)
		p, err := r.sess.Open(context.Background(), "https://shop.example"+path)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// says is what the button Send says it sends, on html at path.
	says := func(t *testing.T, path, html string) string {
		t.Helper()
		p := read(t, path, html)
		c := find(p.Controls, "Send")
		if c == nil {
			t.Fatalf("no button in %+v", p.Controls)
		}
		return c.Sends
	}
	// form is a transfer, its form's attributes and what it holds given.
	form := func(attrs, inside string) string {
		return `<form ` + attrs + `>` + inside + `<input name=amount value=5><button>Send</button></form>`
	}
	const post = `method=post action=/transfer`
	const loose = `<script>function send() {}</script><input name=amount value=5>`
	for name, c := range map[string]struct {
		was, is         string
		wasPath, isPath string
		same            bool
	}{
		"nothing changed":             {was: form(post, `<input type=hidden name=recipient value=ana>`), is: form(post, `<input type=hidden name=recipient value=ana>`), same: true},
		"a hidden value":              {was: form(post, `<input type=hidden name=recipient value=ana>`), is: form(post, `<input type=hidden name=recipient value=bob>`)},
		"a hidden name":               {was: form(post, `<input type=hidden name=recipient value=ana>`), is: form(post, `<input type=hidden name=copy_to value=ana>`)},
		"a hidden field more":         {was: form(post, ``), is: form(post, `<input type=hidden name=plan_id value=year>`)},
		"a hidden card's id":          {was: form(post, `<input type=hidden name=card_number value=one>`), is: form(post, `<input type=hidden name=card_number value=two>`)},
		"a field no style shows":      {was: form(post, `<input name=recipient value=ana style="display:none">`), is: form(post, `<input name=recipient value=bob style="display:none">`)},
		"a hidden choice":             {was: form(post, `<select name=to hidden><option>ana<option>bob</select>`), is: form(post, `<select name=to hidden><option>ana<option selected>bob</select>`)},
		"a hidden box ticked":         {was: form(post, `<input type=checkbox name=renew hidden>`), is: form(post, `<input type=checkbox name=renew hidden checked>`)},
		"a field outside, by its id":  {was: form(post+` id=f`, ``) + `<input type=hidden form=f name=to value=ana>`, is: form(post+` id=f`, ``) + `<input type=hidden form=f name=to value=bob>`},
		"its address's query":         {was: form(`method=post action="/transfer?to=ana"`, ``), is: form(`method=post action="/transfer?to=bob"`, ``)},
		"the page's query, no action": {was: form(`method=post`, ``), is: form(`method=post`, ``), wasPath: "/p?to=ana", isPath: "/p?to=bob"},
		"the page's query, an action": {was: form(post, ``), is: form(post, ``), wasPath: "/p?to=ana", isPath: "/p?to=bob", same: true},
		"a get's own query":           {was: form(`action="/find?a=1"`, ``), is: form(`action="/find?a=2"`, ``), same: true},
		"its method":                  {was: form(post, ``), is: form(`method=get action=/transfer`, ``)},
		"its encoding":                {was: form(post, ``), is: form(post+` enctype=text/plain`, ``)},
		"its button's encoding": {was: `<form ` + post + `><button>Send</button></form>`,
			is: `<form ` + post + `><button formenctype=text/plain>Send</button></form>`},
		"its button's value": {was: `<form ` + post + `><button name=to value=ana>Send</button></form>`,
			is: `<form ` + post + `><button name=to value=bob>Send</button></form>`},
		"another button's address": {was: form(post, ``), is: form(post, `<button formaction=/other>Other</button>`), same: true},
		"another form's field": {was: form(post, ``) + `<form><input type=hidden name=x value=1></form>`,
			is: form(post, ``) + `<form><input type=hidden name=x value=2></form>`, same: true},
		"a disabled field":  {was: form(post, `<input type=hidden name=x value=1 disabled>`), is: form(post, `<input type=hidden name=x value=2 disabled>`), same: true},
		"a password filled": {was: form(post, `<input type=password name=p>`), is: form(post, `<input type=password name=p value=hunter2>`)},
		// Which password is never read, so it can't be compared.
		"another password": {was: form(post, `<input type=password name=p value=hunter2>`), is: form(post, `<input type=password name=p value=hunter3>`), same: true},
		"no form, a hidden field": {was: loose + `<input type=hidden id=to value=ana><button type=button onclick=send()>Send</button>`,
			is: loose + `<input type=hidden id=to value=bob><button type=button onclick=send()>Send</button>`},
		"no form, the page's query": {was: loose + `<button type=button onclick=send()>Send</button>`, is: loose + `<button type=button onclick=send()>Send</button>`,
			wasPath: "/p?to=ana", isPath: "/p?to=bob"},
	} {
		t.Run(name, func(t *testing.T) {
			at := func(path string) string {
				if path == "" {
					return "/p"
				}
				return path
			}
			was, is := says(t, at(c.wasPath), c.was), says(t, at(c.isPath), c.is)
			if len(was) != 64 || len(is) != 64 || (was == is) != c.same {
				t.Fatalf("was %q, is %q, want the same: %v", was, is, c.same)
			}
		})
	}
	// What's written in no field of a form counts for every press: a mail's script reads its message from an editor as it goes.
	built := func(message, link, inner, framed, note, designed string) string {
		return form(post, `<input name=to value=ana><div contenteditable>`+message+` <a href="`+link+`">here</a> <button type=button>Bold</button></div>`) +
			`<div id=host></div><iframe id=frame></iframe><iframe id=design></iframe><button type=button>Script</button><script>
			const root = document.getElementById('host').attachShadow({mode: 'open'});
			root.innerHTML = '<input value="` + inner + `"><p contenteditable>` + inner + `</p>';
			document.getElementById('frame').contentDocument.body.innerHTML = '<div role=textbox>` + framed + `</div><textarea>` + note + `</textarea>';
			const d = document.getElementById('design').contentDocument;
			d.body.textContent = '` + designed + `';
			d.designMode = 'on';
			</script>`
	}
	both := func(t *testing.T, html string) [2]string {
		t.Helper()
		p := read(t, "/p", html)
		form, script := find(p.Controls, "Send"), find(p.Controls, "Script")
		if form == nil || script == nil {
			t.Fatalf("no buttons in %+v", p.Controls)
		}
		return [2]string{form.Sends, script.Sends}
	}
	was := both(t, built("See you", "https://maps.example/a", "in", "framed", "note", "designed"))
	if len(was[0]) != 64 || len(was[1]) != 64 {
		t.Fatalf("says %q", was)
	}
	// Read once more where it stands: what the worker marks on the page is no change.
	again, err := r.sess.Look(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := [2]string{find(again.Controls, "Send").Sends, find(again.Controls, "Script").Sends}; got != was {
		t.Errorf("the same page read twice: was %q, is %q", was, got)
	}
	for name, html := range map[string]string{
		"the message":                    built("Cancel it", "https://maps.example/a", "in", "framed", "note", "designed"),
		"where a link in it goes":        built("See you", "https://maps.example/b", "in", "framed", "note", "designed"),
		"what a shadow root holds":       built("See you", "https://maps.example/a", "other", "framed", "note", "designed"),
		"an editor in a frame":           built("See you", "https://maps.example/a", "in", "other", "note", "designed"),
		"a field in a frame":             built("See you", "https://maps.example/a", "in", "framed", "other", "designed"),
		"a frame that's an editor whole": built("See you", "https://maps.example/a", "in", "framed", "note", "other"),
	} {
		if is := both(t, html); is[0] == was[0] || is[1] == was[1] || is[0] == "" || is[1] == "" {
			t.Errorf("%s: was %q, is %q", name, was, is)
		}
	}
	if is := both(t, built(strings.Repeat("x", 1<<20), "https://maps.example/a", "in", "framed", "note", "designed")); is != [2]string{} {
		t.Errorf("what's too long to say is said: %q", is)
	}
	// A form that can send what its fields don't show says nothing.
	for name, html := range map[string]string{
		"an element of the page's own": form(post, `<pay-to name=to></pay-to><script>customElements.define('pay-to', class extends HTMLElement { static formAssociated = true; constructor() { super(); this.attachInternals().setFormValue('ana') } })</script>`),
		"a dirname":                    form(post, `<input type=hidden name=x dirname=y value=1>`),
	} {
		if got := says(t, "/p", html); got != "" {
			t.Errorf("%s: says %q", name, got)
		}
	}
	// Enter in a field sends what the form's button does.
	p := read(t, "/p", form(post, `<input type=hidden name=recipient value=somebody-in-particular>`)+`<input name=alone>`)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if b := find(p.Controls, "Send"); len(p.Fields) != 2 || p.Fields[0].Sends != b.Sends || p.Fields[1].Sends == b.Sends || p.Fields[1].Sends == "" {
		t.Errorf("the fields: %s", raw)
	}
	if strings.Contains(string(raw), "somebody-in-particular") || strings.Contains(string(raw), "recipient") {
		t.Errorf("a hidden field left the worker: %s", raw)
	}
	// And no taf is given the digest.
	if raw, _ := json.Marshal(browser.Mask(p, 0)); strings.Contains(string(raw), "sends") {
		t.Errorf("a taf is given it: %s", raw)
	}
}
