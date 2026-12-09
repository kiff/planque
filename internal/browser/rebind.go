package browser

// CodeApprovedStepGone: a step the owner approved, on a page whose read
// changed since, has no one field, control or link left that the step's
// words fit. Nothing ran. The taf tells the owner, and doesn't ask again for
// the same step.
const CodeApprovedStepGone = "approved_step_gone"

// withRef is st naming ref in place of its own.
func withRef(st Step, ref string) Step {
	switch {
	case st.Fill != "":
		st.Fill = ref
	case st.Select != "":
		st.Select = ref
	case st.Click != "":
		st.Click = ref
	case st.Tick != "":
		st.Tick = ref
	case st.Press != "":
		st.Press = ref
	case st.Scroll != "" && !ScrollPage(st.Scroll):
		st.Scroll = ref
	}
	return st
}

// KindOf is a ref's kind on p: a field's own kind (text, search, email,
// password, ...), "control" or "link"; "" when p has no such ref.
func KindOf(p Page, ref string) string {
	for _, f := range p.Fields {
		if f.Ref == ref {
			return f.Kind
		}
	}
	for _, c := range p.Controls {
		if c.Ref == ref {
			return "control"
		}
	}
	for _, l := range p.Links {
		if l.Ref == ref {
			return "link"
		}
	}
	return ""
}

// Rebind puts steps the owner approved on the page as it reads now, when the
// read they were built on has changed since (a page whose tiles or
// carousels move re-reads under a new id within seconds). A ref is only
// good for its own read, so each step is matched again by what the owner
// read on the held call: its words, and whether it submits or where it goes.
// A step is moved to the one field, control or link of this page that it
// fits as a step built on this read would (Refuse and Matches both pass),
// never to one of two, and only to one of the kind its ref had on the read
// the owner approved (was: that ref's kind there, as KindOf gives it; a
// search box never becomes a password field). A step with no words (a scroll of the page, back)
// keeps no ref and moves as it is. Any step that fits none, or more than
// one, is CodeApprovedStepGone, and nothing is moved.
func Rebind(p Page, steps []Step, was func(ref string) string) ([]Step, string, string) {
	refs := make([]string, 0, len(p.Fields)+len(p.Controls)+len(p.Links))
	for _, f := range p.Fields {
		refs = append(refs, f.Ref)
	}
	for _, c := range p.Controls {
		refs = append(refs, c.Ref)
	}
	for _, l := range p.Links {
		refs = append(refs, l.Ref)
	}
	out := make([]Step, len(steps))
	for i, st := range steps {
		if st.Ref() == "" {
			out[i] = st
			continue
		}
		kind := was(st.Ref())
		if st.Label == "" || kind == "" {
			return nil, CodeApprovedStepGone, "the page changed since the owner approved this, and what they approved can't be found again: nothing was done"
		}
		var fits []Step
		for _, ref := range refs {
			if KindOf(p, ref) != kind {
				continue
			}
			moved := withRef(st, ref)
			if code, _ := Refuse(p, moved); code != "" {
				continue
			}
			if code, _ := Matches(p, moved); code != "" {
				continue
			}
			fits = append(fits, moved)
		}
		switch len(fits) {
		case 1:
			out[i] = fits[0]
		case 0:
			return nil, CodeApprovedStepGone, "the page changed since the owner approved this, and what they approved (\"" + st.Label + "\") isn't on it any more: nothing was done"
		default:
			return nil, CodeApprovedStepGone, "the page changed since the owner approved this, and \"" + st.Label + "\" is now more than one thing on it: nothing was done"
		}
	}
	return out, "", ""
}
