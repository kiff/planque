package planque

import (
	"fmt"
	"strings"

	"github.com/kiff/planque/internal/browser"
)

// A press that may place an order (browser.MayOrder): the page shows a total,
// or a word says so, and nothing tells for certain. An address page with its
// summary beside it looks the same as a one-page order by invoice, so it isn't
// refused, and it's never let go by a Card: its person says yes to this very
// press, with the page's total in the step that they read, and it's the last
// thing their yes does. KIFF knows no such key in a step, so a call that has it
// is one it can't read, and asks.

// orderAsk says why steps with such a press don't run: its code and words, or
// "" where they may. approval is the call's own yes, from its permit.
func orderAsk(steps []browser.Step, approval string) (code, why string) {
	for i, st := range steps {
		switch {
		case st.MayOrder == "":
		case i < len(steps)-1:
			return CodeBadArguments, fmt.Sprintf("step %d may place an order: it's the call's last step, and what follows is another call", i+1)
		case approval == "":
			return browser.CodeMayOrder, fmt.Sprintf("step %d may place an order, so it goes only on your person's own yes to this step, or when they press it themselves (%s)", i+1, browseHand)
		}
	}
	return "", ""
}

// saysOrder adds to a call's answer that an order may have been placed: after a
// press that sent a form and left a page with an order's number that the page
// before didn't show, and after one that could place an order and whose ending
// nobody knows. One that could, and left a page with no such number, is said to
// go by that page. before is the page the steps began on.
func saysOrder(res any, steps []browser.Step, before browser.Page, state string) any {
	r, _ := res.(map[string]any)
	sc, _ := r["structuredContent"].(map[string]any)
	if len(steps) == 0 || sc == nil {
		return res
	}
	last := steps[len(steps)-1]
	if ran, _ := sc["steps_run"].(int); ran < len(steps) && state != OpUnknown {
		return res
	}
	after, _ := sc["page"].(browser.Page)
	number := browser.OrderRef(after.Text)
	if number == browser.OrderRef(browser.Mask(before, 0).Text) {
		number = ""
	}
	switch {
	case number != "" && (last.MayOrder != "" || sentAForm(steps)), last.MayOrder != "" && state == OpUnknown:
	case last.MayOrder != "":
		return withLine(r, "The last step could place an order, and the page after it shows no order number: go by what that page says.")
	default:
		return res
	}
	said, words := map[string]any{}, []string{"An order may have been placed by this call"}
	if last.MayOrder != "" {
		said["total"] = last.MayOrder
		words = append(words, "total: "+last.MayOrder)
	}
	if number != "" {
		said["order"] = number
		words = append(words, "order number: "+number)
	}
	sc["may_have_ordered"] = said
	return withLine(r, strings.Join(words, "; ")+". Tell your person so, and don't press it again.")
}

// sentAForm says whether a step of steps sent a form that posts, or one the
// page says the site of alone.
func sentAForm(steps []browser.Step) bool {
	for _, st := range steps {
		if mark, said := browser.SaidForm(st.Form); said && (mark.HostOnly() || mark.Method == "post") {
			return true
		}
	}
	return false
}
