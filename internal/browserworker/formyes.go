package browserworker

import (
	"net/url"
	"slices"

	"github.com/kiff/planque/internal/browser"
)

// yesOpens says whether a yes (browser.FormYes) stands for what the armed
// form sends. It does where all of this holds, read by the worker itself:
//   - the step names a form that posts, with each name it sends (one that
//     says its site alone goes by opensOwn);
//   - the form goes to the site its page is on;
//   - every field of it that a step filled is one that this call named.
//
// Anywhere else the send meets the fence as if nobody had said yes.
func yesOpens(yes *browser.FormYes, mark browser.FormMark, form armedForm, touched map[string]bool) bool {
	if yes == nil || mark.Method != "post" || len(mark.Fields) == 0 || !sameOrigin(form.From, mark.Action) {
		return false
	}
	for _, ref := range form.Refs {
		if touched[ref] && !slices.Contains(yes.Named, ref) {
			return false
		}
	}
	return true
}

// opensOwn says whether a yes stands for a form that says its site alone: one
// with an address, a name or another detail of somebody's in it. Its person was
// shown the call's own steps, so it does where the worker reads all of this:
//   - the form posts (one that goes by GET goes to the site its step says, with
//     a yes or without), to the site its page is on, the one the step says;
//   - no password, card, code or file is in it, filled or not;
//   - nothing of a person's goes in it that the page doesn't show;
//   - each field that the page shows filled in or chosen was written by a step
//     of this call, with the value that's in it now (formread.js "arm").
//
// unsaid are the refs of the fields that keep it from that alone: the call can
// say them, so the step is refused with their names before anything is pressed.
func opensOwn(mark browser.FormMark, form armedForm) (opens bool, unsaid []string) {
	if !form.Posts || form.Secret || form.Unshown || !sameOrigin(form.From, form.To) || !sameOrigin(form.To, mark.Host) {
		return false, nil
	}
	return len(form.Unsaid) == 0, form.Unsaid
}

// wrote are the fields that this call named and that a step did fill in.
func wrote(yes *browser.FormYes, touched map[string]bool) []string {
	out := []string{}
	for _, ref := range yes.Named {
		if touched[ref] {
			out = append(out, ref)
		}
	}
	return out
}

// sameOrigin says a and b are addresses at one scheme, host and port.
func sameOrigin(a, b string) bool {
	x, errA := url.Parse(a)
	y, errB := url.Parse(b)
	return errA == nil && errB == nil && x.Hostname() != "" && formOrigin(x) == formOrigin(y)
}
