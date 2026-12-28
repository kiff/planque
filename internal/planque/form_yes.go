package planque

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/browser"
)

// formYes is the yes that goes to the hosted browser with step, on a call its
// person approved: only where the call itself named the form it posts with
// each name it sends, since that's what they were shown, or the site that it
// goes to where it holds something of a person's. before are the
// call's steps ahead of it, and the fields they filled are the only ones that
// the worker lets the form carry as filled (browser.FormYes): of a form that
// says its site alone, the only ones it may carry at all
// (browserworker/formyes.go).
func (s *Server) formYes(ctx context.Context, before []browser.Step, step browser.Step) *browser.FormYes {
	mark, said := browser.SaidForm(step.Form)
	if !said || !mark.HostOnly() && (mark.Method != "post" || len(mark.Fields) == 0) || !s.takesFormYes(ctx) {
		return nil
	}
	yes := &browser.FormYes{}
	for _, st := range before {
		if st.Fill != "" || st.Select != "" {
			yes.Named = append(yes.Named, st.Ref())
		}
	}
	return yes
}

// takesFormYes says the hosted worker takes a step's yes. An older one holds
// each form that posts, as it did.
func (s *Server) takesFormYes(ctx context.Context) bool {
	if _, reads := s.Browser.(contractReader); !reads {
		return true
	}
	state, n := s.workerState(ctx)
	return state == workerCurrent && n >= browser.FormYesContract
}

// unsaidWhy names the fields of page that a step's form also sends and that no
// step of its call wrote, so its person wasn't shown them.
func unsaidWhy(page browser.Page, refs []string) string {
	var names []string
	for _, f := range browser.Mask(page, 0).Fields {
		if slices.Contains(refs, f.Ref) {
			names = append(names, fmt.Sprintf("%q (%s)", f.Label, f.Ref))
		}
	}
	if len(names) < len(refs) {
		names = append(names, "another that the read doesn't list")
	}
	return "the form holds something of your person's, and it also sends what the page has in " + strings.Join(names, ", ") +
		", which no step of this call wrote, so nobody was shown it. Call again with a step for each one, filled or chosen as it should be sent"
}
