package planque

import (
	"context"

	"github.com/kiff/planque/internal/browser"
)

// formYes is the yes that goes to the hosted browser with step, on a call its
// person approved: only where the call itself named the form it posts with
// each name it sends, since that's what they were shown. before are the
// call's steps ahead of it, and the fields they filled are the only ones that
// the worker lets the form carry as filled (browser.FormYes).
func (s *Server) formYes(ctx context.Context, before []browser.Step, step browser.Step) *browser.FormYes {
	mark, said := browser.SaidForm(step.Form)
	if !said || mark.Method != "post" || len(mark.Fields) == 0 || !s.takesFormYes(ctx) {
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
