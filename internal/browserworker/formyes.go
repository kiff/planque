package browserworker

import (
	"net/url"
	"slices"

	"github.com/kiff/planque/internal/browser"
)

// yesOpens says whether a yes (browser.FormYes) stands for what the armed
// form sends. It does where all of this holds, read by the worker itself:
//   - the step names a form that posts, with each name it sends: never one
//     that says its site alone, which is what a password, a card, a person's
//     own data or a file makes of it;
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

// sameOrigin says a and b are addresses at one scheme, host and port.
func sameOrigin(a, b string) bool {
	x, errA := url.Parse(a)
	y, errB := url.Parse(b)
	return errA == nil && errB == nil && x.Hostname() != "" && formOrigin(x) == formOrigin(y)
}
