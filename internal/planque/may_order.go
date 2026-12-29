package planque

import (
	"context"
	"fmt"
	"strings"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/permit"
)

// A press that may place an order (browser.MayOrder): the page shows a total,
// or a word says so, and nothing tells for certain. An address page with its
// summary beside it looks the same as a one-page order by invoice, so it isn't
// refused, and it's never let go by a Card: its person says yes to this very
// press, with the page's total in the step that they read, and it's the last
// thing their yes does. KIFF knows no such key in a step, so a call that has it
// is one it can't read, and asks.

// asksOfOrders says such a press is asked about, and not refused: in the browser
// planque runs, where its worker tells a word from a fact. An older worker's
// page, and one in the owner's own Chrome, is held to the stricter rule
// (browser.MayPay), so nobody says yes to what the browser then refuses.
func (s *Server) asksOfOrders(ctx context.Context, sess browser.Session) bool {
	if chromeSess(sess) {
		return false
	}
	state, n := s.workerState(ctx)
	return state == workerCurrent && n >= browser.OrderFactsContract
}

// shown is page as a taf reads it in sess.
func (s *Server) shown(ctx context.Context, sess browser.Session, page browser.Page) browser.Page {
	out := browser.Mask(page, maxPageText)
	if s.asksOfOrders(ctx, sess) {
		out = browser.Shown(page, maxPageText)
	}
	if told := toldURL(ctx, realURL(page)); told != "" {
		out.URL = told
	}
	return out
}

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

// orderSeen is what a call's presses may have done to an order, as they end.
type orderSeen struct {
	may     bool   // the press that ran could place one
	total   string // the page's total for it, where it shows one
	number  string // an order's number that wasn't on the page before a press
	unknown bool   // nobody knows how that press ended: no page of it was read
	// counts are the numbers that a page's own request sent and no field of it
	// showed, and how says who knew of them before it went.
	counts map[string]string
	how    string
}

// left notes that st ran on the page before and left the page after.
func (o *orderSeen) left(st browser.Step, before, after browser.Page) {
	if st.MayOrder != "" || sentAForm(st) {
		o.sent(st, browser.Mask(before, 0).Text, after)
	}
}

// sent notes that st's request went, from a page that showed the orders' numbers
// in before, and left the page after.
func (o *orderSeen) sent(st browser.Step, before string, after browser.Page) {
	o.pressed(st)
	if n := browser.NewOrderRef(before, browser.Mask(after, 0).Text); n != "" {
		o.number = n
	}
}

// unread notes that st may have run, and that no page of it was read.
func (o *orderSeen) unread(st browser.Step) {
	o.pressed(st)
	o.unknown = o.may
}

func (o *orderSeen) pressed(st browser.Step) {
	if st.MayOrder == "" {
		return
	}
	o.may = true
	if !strings.HasPrefix(st.MayOrder, browser.NoTotal) {
		o.total = st.MayOrder
	}
}

// button notes the numbers that a page's own request sent and no field showed.
// Said before it went, a person's yes was to them, or their Card's word let the
// call go that named them.
func (o *orderSeen) button(counts map[string]string, said bool, p permit.Permit) {
	switch o.counts = counts; {
	case !said:
		o.how = "and nobody was shown them before"
	case p.Approval != "":
		o.how = "as they were shown for the yes"
	default:
		o.how = "as this call's form said them, and nobody was asked"
	}
}

// says adds to a call's answer that an order may have been placed: where a
// press left a page with a new order's number, and where one that could place
// an order ended without anybody knowing how. One that could, and left a page
// with no such number, is said to go by that page.
func (o *orderSeen) says(res any) any {
	r, _ := res.(map[string]any)
	sc, _ := r["structuredContent"].(map[string]any)
	if sc != nil && len(o.counts) > 0 {
		// The page's own words don't say what its button sent, so what a cart
		// holds after it is read, and not worked out.
		sc["sent"] = o.counts
		r = withLine(r, "The page's button sent these numbers itself ("+saidNumbers(o.counts)+"), "+o.how+". Read what the cart holds now: where it isn't what was meant, tell your person and ask before anything is paid.").(map[string]any)
		res = r
	}
	switch {
	case sc == nil:
		return res
	case o.number != "" || o.unknown:
	case o.may:
		return withLine(r, "The last step could place an order, and the page after it shows no new order number: go by what that page says.")
	default:
		return res
	}
	said, words := map[string]any{}, []string{"An order may have been placed by this call"}
	if o.total != "" {
		said["total"] = o.total
		words = append(words, "total: "+o.total)
	}
	if o.number != "" {
		said["order"] = o.number
		words = append(words, "order number: "+o.number)
	}
	sc["may_have_ordered"] = said
	return withLine(r, strings.Join(words, "; ")+". Tell your person so, and don't press it again.")
}

// sentAForm says whether st sent a form that posts, or one the page says the
// site of alone.
func sentAForm(st browser.Step) bool {
	mark, said := browser.SaidForm(st.Form)
	return said && (mark.HostOnly() || mark.Method == "post")
}
