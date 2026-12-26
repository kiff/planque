package planque

import (
	"context"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/permit"
)

// rebound is an approved call's re-bind: the read its steps were built on,
// and the read they ran on.
type rebound struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// approvedRebind holds an approved call to the page its owner approved it on,
// in either browser, and puts its steps on that page as it reads now. The yes
// covers what the held call showed: the site, each step's field or control
// (its words and kind), the text typed, and what a submit sends. A page moves
// while its owner reads the card (tiles, a clock), and reads under a new id;
// it can also change what a button sends, and read under the same one, since
// a read leaves values out: the call names the showing it was built on. So it runs under all of these, else nothing does,
// and the taf reads the page again and asks again:
//   - the permit names the owner's approval (KIFF's signed release, never
//     anything the taf sends);
//   - the read the steps name was shown to the taf, and that showing of it is
//     kept (keepShown);
//   - the page is at the same origin and path as that read (query and hash
//     may differ);
//   - the page takes no payment if that read didn't;
//   - each step fits one part of the page only, of the same kind, with the
//     same words, submits and link host, that a step is allowed on at all
//     (browser.Rebind: never a password, card or code field);
//   - a step that submits would send what it would have sent then: the same
//     form, each of its fields with its value, and the same checkout
//     (shownRead.sendsAs). The page is read before the call's own first step,
//     so what the call itself types isn't a change;
//   - the text and submits are the approved call's own, unchanged.
//
// A field the page hides isn't in its read, so its value isn't compared.
//
// A call KIFF allowed without the owner's yes is left as it is, on the exact
// read it names. The approved call is one operation: run or refused once,
// never sent again.
func (s *Server) approvedRebind(ctx context.Context, g *Grant, p permit.Permit, a *browserArgs, page browser.Page) (*rebound, string, string) {
	if p.Approval == "" || len(a.Steps) == 0 {
		return nil, "", ""
	}
	changed := func(why string) (*rebound, string, string) {
		return nil, browser.CodePageChanged, why + ", so nothing was done: read the page again, and ask for the step as it is there"
	}
	from := a.Read
	if from == "" {
		// Set aside as not the last shown (chrome_call.go): the read the call
		// named, which counts only if it was shown with its refs and is kept.
		from = a.named
	}
	was, err := s.shownNamed(ctx, g, from, a.showing)
	if err != nil {
		return nil, CodeRecordUnavailable, "planque could not read the page the owner approved this on"
	}
	if was == nil {
		return changed("the page the owner approved this on isn't kept, or the call doesn't say which showing of it (its read, whole)")
	}
	is := shownAs(page, was.Salt)
	if is.Where != was.Where {
		return changed("the browser isn't on the page the owner approved this on any more")
	}
	if is.Pays && !was.Pays {
		return changed("the page takes a payment now, and didn't when the owner approved this")
	}
	now, steps := browser.Read(page), a.Steps
	if from != now {
		var code, why string
		if steps, code, why = browser.Rebind(page, a.Steps, func(ref string) string { return was.part(ref).Kind }); code != "" {
			return changed(why)
		}
	}
	for i, st := range steps {
		if browser.Submitting(page, st) && !was.sendsAs(is, a.Steps[i].Ref(), st.Ref()) {
			return changed("what \"" + st.Label + "\" sends isn't what it was when the owner approved it (its form, a field's value, or the checkout)")
		}
	}
	a.Steps, a.Read, a.unshown, a.named = steps, now, false, ""
	if from == now {
		return nil, "", ""
	}
	return &rebound{From: from, To: now}, "", ""
}
