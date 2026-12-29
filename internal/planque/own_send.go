package planque

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// A shop's cart is often filled by a script of the page, and not by a form.
// What's judged is then the request that leaves the browser, and not the press
// that causes it: the worker keeps the request paused and says what it is, as
// a form's mark (browserworker/ownsend.go); the taf makes the same call again
// with that mark on the step, KIFF decides on it, and planque lets that one
// request go, by its id and its digest, once. Only where the mark is whole: a
// request with a value that can't be accounted for is its person's to see and
// send (send_hand.go).

// ownSendKept is how long a request's digest is kept for a yes that comes
// late: longer than the longest wait a Card can give a held call.
const ownSendKept = 8 * 24 * time.Hour

// ownSend is one request that a step's page tried to send by itself, as the
// taf was told of it. None of its values is kept.
type ownSend struct {
	Hold   string `json:"hold"`
	Digest string `json:"digest"`
	// Form is what the step said of its form before, if anything.
	Form json.RawMessage `json:"form,omitempty"`
	// Submits is whether it said that it submits.
	Submits bool `json:"submits,omitempty"`
	// Before is the page that the step ran on: its address and title alone.
	Before pageNote `json:"before"`
	// Orders are the orders' numbers that page showed, so an older one isn't
	// said as this send's.
	Orders string `json:"orders,omitempty"`
}

// skOwnSend is a request's key: the grant, and the call that sends it, whole:
// its address, its steps up to the one that sends, and the mark on that one.
func skOwnSend(grant, url string, steps []browser.Step, mark browser.FormMark) string {
	steps = append([]browser.Step(nil), steps...)
	last := &steps[len(steps)-1]
	last.Form, last.Submits = nil, false
	b, _ := json.Marshal(struct {
		URL   string
		Steps []browser.Step
		Mark  browser.FormMark
	}{url, steps, mark})
	sum := sha256.Sum256(b)
	return "OWNSEND#" + grant + "#" + hex.EncodeToString(sum[:])
}

// wholeMark is the mark a step says, when it says each field: never a form's
// host alone.
func wholeMark(st browser.Step) (browser.FormMark, bool) {
	mark, said := browser.SaidForm(st.Form)
	return mark, said && !mark.HostOnly() && len(mark.Fields) > 0
}

// sameSend says two marks are of one request: the same method, address, way
// of sending and names, each as often, and the same numbers said.
func sameSend(a, b browser.FormMark) bool {
	return a.Method == b.Method && a.Action == b.Action && a.Enctype == b.Enctype && maps.Equal(a.Fields, b.Fields) && maps.Equal(a.Counts, b.Counts)
}

// readOwnSend finds the request a's last step names, if a call before it was
// told of one, and puts back what the step said of its form then: the mark is
// the request's, and the page is held to its own.
func (s *Server) readOwnSend(ctx context.Context, g *Grant, a *browserArgs) error {
	if len(a.Steps) == 0 {
		return nil
	}
	last := len(a.Steps) - 1
	mark, whole := wholeMark(a.Steps[last])
	if !whole {
		return nil
	}
	sk := skOwnSend(g.ID, a.URL, a.Steps, mark)
	var own ownSend
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), sk, &own); errors.Is(err, errNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	a.own, a.ownKey, a.counts = &own, sk, mark.Counts
	a.Steps = append([]browser.Step(nil), a.Steps...)
	a.Steps[last].Form, a.Steps[last].Submits = own.Form, own.Submits
	return nil
}

// claimOwnSend takes the request a names out of the store: the one call whose
// delete finds it may send it, once.
func (s *Server) claimOwnSend(ctx context.Context, g *Grant, a browserArgs) bool {
	_, found, err := s.KV.Delete(ctx, tenantPK(g.Tenant), a.ownKey)
	return err == nil && found
}

// ownSendWaits keeps what step i of the call as it was said tried to send, so
// that the same call with its mark sends it. A small number that no field
// shows and no step typed is said in held's mark (counts), so whoever is asked
// reads it. False where the mark isn't whole, where the request carries a
// quantity that can't be said, or where no call can come back to this session:
// it's then the person's to see and send.
func (s *Server) ownSendWaits(ctx context.Context, g *Grant, p permit.Permit, call *hostedCall, sess browser.Session, u string, said []browser.Step, held *browser.HeldSendError, page browser.Page) bool {
	if call == nil || held.Hold == "" || held.Digest == "" || held.Mark == nil || !s.keepsRun(p) {
		return false
	}
	// Whole as a step can say it, or nobody could name it.
	form, err := json.Marshal(held.Mark)
	if err != nil {
		return false
	}
	mark, whole := wholeMark(browser.Step{Form: form})
	if !whole {
		return false
	}
	counts, ok := asShown(ctx, sess, said, page, mark)
	if !ok {
		return false
	}
	mark.Counts = counts
	held.Mark = &mark
	last := said[len(said)-1]
	own := ownSend{Hold: held.Hold, Digest: held.Digest, Form: last.Form, Submits: last.Submits, Before: pageNote{URL: answerURL(page.URL), Title: browser.MaskShown(page.Title, "")},
		Orders: strings.Join(browser.OrderRefs(browser.Mask(page, 0).Text), " ")}
	it := store.Item{PK: tenantPK(g.Tenant), SK: skOwnSend(g.ID, u, said, mark), Ver: 1, TTL: s.now().Add(ownSendKept).Unix()}
	if err := putDoc(ctx, s.KV, it, own, store.Cond{}); err != nil {
		s.log().WarnContext(ctx, "what a page's script would send wasn't kept", slog.String("grant", g.ID), logerr.Err(err))
		return false
	}
	call.waits = true
	return true
}

// ownSendAnswer tells the taf what the page's script would send, and how it
// goes.
func ownSendAnswer(step, ran int, held *browser.HeldSendError) map[string]any {
	why := fmt.Sprintf("step %d: the page's own script tried to send (%s to %s), and planque keeps that request paused; whether it goes is decided on what it is", step, held.Method, held.Origin)
	res := browserRefusal(browser.CodeHeldSend, why, ran > 0)
	sc := res["structuredContent"].(map[string]any)
	sc["steps_run"], sc["state"] = ran, "waits"
	sc["held"] = map[string]any{"method": held.Method, "origin": held.Origin}
	return giveBack(res, fmt.Sprintf("Make this same call again, its steps up to step %d, with this form and submits: true on step %d. That request then goes once, as it is.", step, step),
		"form", held.Mark)
}

// giveBack adds to a refusal what the taf does next, and the one thing it says
// back in that call, in the text as well: a taf reads a tool's text, and what
// stands beside it alone never reaches it. A form's names are the page's.
func giveBack(res map[string]any, next, name string, value any) map[string]any {
	sc := res["structuredContent"].(map[string]any)
	sc["next"], sc[name] = next, value
	said, _ := json.Marshal(map[string]any{name: value})
	text := res["content"].([]map[string]string)[0]["text"]
	res["content"] = toolResult(text+" "+next+"\n"+string(said)+"\n"+strings.TrimSpace(dataNotInstructions), true)["content"]
	return res
}

// letGo lets the session's paused request go, by its id and its digest. sent
// is false where it's known that nothing left.
func letGo(ctx context.Context, sess browser.Session, hold, digest string) (page browser.Page, sent bool, err error) {
	holder, ok := sess.(browser.Holder)
	if !ok {
		return browser.Page{}, false, browser.ErrHeldGone
	}
	page, err = holder.Release(ctx, hold, digest)
	for _, none := range []error{browser.ErrHeldGone, browser.ErrHeldLapsed, browser.ErrHeldMismatch, browser.ErrResting} {
		if errors.Is(err, none) {
			return browser.Page{}, false, err
		}
	}
	return page, true, err
}

// sendOwnKept sends the request that a names and that its run's session still
// keeps paused, on the page as it stands: nothing is opened or clicked again.
// False where the session has it no more, and nothing was sent: the call then
// goes the way of a late yes.
func (s *Server) sendOwnKept(ctx context.Context, g *Grant, p permit.Permit, sess browser.Session, a *browserArgs) (string, any, bool) {
	if !s.claimOwnSend(ctx, g, *a) {
		// Another call has it: this one sends nothing.
		return OpNotSent, ownSendGone(p, 0), true
	}
	a.ownKey = ""
	page, sent, err := letGo(ctx, sess, a.own.Hold, a.own.Digest)
	if !sent {
		return "", nil, false
	}
	n, order := len(a.Steps), &orderSeen{}
	last := a.Steps[n-1]
	if err != nil {
		order.unread(last)
		return OpUnknown, order.says(s.ownSendUnread(ctx, g, p, a.Steps, a.own.Before.URL, n, n-1, err)), true
	}
	g.event(s.now(), "what a page's script sends went, as it was decided on ("+digestShort(a.own.Digest)+")")
	_ = s.saveGrant(ctx, g)
	s.noteWatch(ctx, g, p.Run, sess, page, watchStep(n, n, page))
	if res := s.stoppedAt(ctx, g, sess, page, n, n); res != nil {
		order.unread(last)
		return OpDone, order.says(res), true
	}
	order.sent(last, a.own.Orders, page)
	order.button(a.counts, true, p)
	return OpDone, order.says(s.acted(ctx, g, p, sess, browser.Page{URL: a.own.Before.URL, Title: a.own.Before.Title}, page, n, nil)), true
}

// ownSendUnread answers a release whose end isn't known: the request may have
// gone, so nothing sends it again.
func (s *Server) ownSendUnread(ctx context.Context, g *Grant, p permit.Permit, steps []browser.Step, u string, step, ran int, err error) any {
	s.log().WarnContext(ctx, "a page's own request was let go and its page wasn't read", slog.String("grant", g.ID), slog.String("op", p.Op), logerr.Err(err))
	on := make([]string, step)
	for i := range on {
		on[i] = u
	}
	s.markActUnsure(ctx, g, p.Run, steps, on, step-1)
	res := toolResult(fmt.Sprintf("Step %d's request was let go, and the page after it couldn't be read: whether it arrived isn't known. planque will not send it again; read the page before a new call.", step), true)
	return actUnknownData(res, step, ran, u)
}

// ownSendGone says that a yes, or an allowed call, met another page than the
// one it was for: nothing was sent, and nobody is asked again by itself.
func ownSendGone(p permit.Permit, ran int) map[string]any {
	text := "Nothing was sent: the page changed since you said yes."
	if p.Approval == "" {
		text = "Nothing was sent: the page changed since this was read."
	}
	res := browserRefusal(browser.CodePageChanged, "the page changed", ran > 0)
	res["content"] = toolResult(text, true)["content"]
	sc := res["structuredContent"].(map[string]any)
	sc["steps_run"], sc["say"] = ran, text
	return res
}

// goesNow lets go, within this call, what step's page tried to send by
// itself, where it's the very request that the call was decided on: the one it
// names (own_send.go), by its digest, or one that is no more than the form
// that the step said. held is then no longer open. sent is false for any
// other, and it stays held. unsaid are the numbers in it that no field of the
// page shows. Where they're to be said first, there's none: on a yes, and on
// a purchase's own step that its Card let go (Permit.ToBuy), since money follows
// it. Any other step goes, and the answer tells them.
func (s *Server) goesNow(ctx context.Context, sess browser.Session, a browserArgs, own, first bool, page browser.Page, said browser.Step, held *browser.HeldSendError) (after browser.Page, sent bool, unsaid map[string]string, err error) {
	if held.Hold == "" || held.Digest == "" {
		return browser.Page{}, false, nil, nil
	}
	if own {
		if subtle.ConstantTimeCompare([]byte(held.Digest), []byte(a.own.Digest)) != 1 {
			return browser.Page{}, false, nil, nil
		}
	} else if mark, whole := wholeMark(said); !whole || held.Mark == nil || !sameSend(mark, *held.Mark) {
		return browser.Page{}, false, nil, nil
	} else {
		var ok bool
		if unsaid, ok = asShown(ctx, sess, a.Steps, page, mark); first && (!ok || len(unsaid) > 0) {
			return browser.Page{}, false, nil, nil
		}
	}
	after, sent, err = letGo(ctx, sess, held.Hold, held.Digest)
	return after, sent, unsaid, err
}

// asShown says that each quantity in the paused request, which mark names, is
// one that its person can read before their yes: under a field's own name, what
// one of steps put into that field, or what the page shows in it. What a step
// typed goes too: a request without it is another one. Where a field shows a
// number, nothing goes under its name but what it shows, however that's
// written: a site's server may read 1,000 in "1,000" and 20 in "20 pcs". A
// long number under a name that no field has is the page's own id. What the
// request's view leaves out or hides isn't shown.
//
// A small number that nobody could read there is unsaid, by its name, and goes
// only once a mark has said it. It can be said where no field stands under its
// name with words or a number of its own, and never on a page that holds a
// card or a one-time code: three digits may be that code. Where it can't be
// said, ok is false, and unsaid still has it for a call that nobody was asked
// about, but for one that may be such a code.
func asShown(ctx context.Context, sess browser.Session, steps []browser.Step, page browser.Page, mark browser.FormMark) (unsaid map[string]string, ok bool) {
	holder, ok := sess.(browser.Holder)
	if !ok {
		return nil, false
	}
	view, err := holder.Held(ctx)
	if err != nil {
		return nil, false
	}
	code := slices.ContainsFunc(page.Fields, func(f browser.Field) bool { return (f.Kind == "card" || f.Kind == "code") && f.Filled })
	typed, chosen := map[string]string{}, map[string]string{}
	for _, st := range steps {
		if st.Fill != "" {
			typed[st.Fill] = st.Value
		}
		if st.Select != "" {
			chosen[st.Select] = st.Option
		}
	}
	type value struct{ name, value string }
	shown, owed := map[value]int{}, map[value]int{}
	// said is each name that a field shows, and counts those where it shows a
	// number.
	said, counts := map[string]bool{}, map[string]bool{}
	// secret is each name under which the page asks for a card or a code.
	secret := map[string]bool{}
	for _, f := range page.Fields {
		v := value{f.Name, f.Value}
		if o, ok := chosen[f.Ref]; ok {
			v.value = o
		}
		if t, ok := typed[f.Ref]; ok {
			v.value = t
			if figure(t) {
				owed[v]++
			}
		}
		if f.Name != "" {
			shown[v]++
			secret[f.Name] = secret[f.Name] || f.Kind == "card" || f.Kind == "code"
			said[f.Name] = said[f.Name] || figure(v.value) || !choice(f.Kind)
			counts[f.Name] = counts[f.Name] || !choice(f.Kind) && (f.Kind == "number" || numbered(v.value))
		}
	}
	names := map[string]int{}
	for _, f := range view.Fields {
		names[f.Name]++
	}
	if !maps.Equal(names, mark.Fields) {
		return nil, false
	}
	for i, f := range slices.Concat(view.Fields, view.Query) {
		if f.Masked && f.Length <= 3 {
			// It may be one, and the view hides it.
			ok = false
			continue
		}
		if !counts[f.Name] && !smallNumber(f.Value) && (!numbered(f.Value) || !said[f.Name]) {
			// Words where no number is shown, or a long number that no field
			// shows: a product's id.
			continue
		}
		v := value{f.Name, f.Value}
		if shown[v] == 0 {
			// A mark says the body's names alone, and none that a field of the
			// page shows something else under.
			ok = ok && !code && !said[f.Name] && i < len(view.Fields)
			if code || secret[f.Name] || !contract.SmallNumbers(f.Value, 1) {
				// It may be a code, or it's no plain number: not told either.
				ok = false
				continue
			}
			if unsaid == nil {
				unsaid = map[string]string{}
			}
			if unsaid[f.Name] != "" {
				unsaid[f.Name] += ", "
			}
			unsaid[f.Name] += f.Value
			continue
		}
		shown[v]--
		owed[v]--
	}
	for _, n := range owed {
		ok = ok && n <= 0
	}
	return unsaid, ok
}

// saidNumbers writes counts as a line, in the names' order.
func saidNumbers(counts map[string]string) string {
	var line []string
	for _, name := range slices.Sorted(maps.Keys(counts)) {
		line = append(line, name+": "+counts[name])
	}
	return strings.Join(line, "; ")
}

// smallNumber says whether v may be how many of a thing.
func smallNumber(v string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	return err == nil && n >= 0 && n < 1000
}

// figure says whether v is a number, of any length.
func figure(v string) bool {
	_, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	return err == nil || errors.Is(err, strconv.ErrRange)
}

// numbered says whether v begins with a number, in any script's digits: what a
// field shows is a number to its person as "1,000" and "20 pcs" too.
func numbered(v string) bool {
	r, _ := utf8.DecodeRuneInString(strings.TrimLeft(v, " \t\n\u00a0+-.,"))
	return unicode.IsNumber(r)
}

// choice says whether a field of this kind sends a code of the page's own for
// what its person reads in it.
func choice(kind string) bool {
	return kind == "select" || kind == "checkbox" || kind == "radio"
}

// dropHeld fails a held request that nothing sends.
func (s *Server) dropHeld(ctx context.Context, sess browser.Session, held *browser.HeldSendError) {
	if holder, ok := sess.(browser.Holder); ok && held.Hold != "" {
		if err := holder.Drop(ctx, held.Hold); err != nil {
			s.log().WarnContext(ctx, "a request that nobody sends wasn't dropped", logerr.Err(err))
		}
	}
}

// stoppedAt is the answer of a call whose step left the browser on a page
// that ends the route: off the grant's sites, or one that refused. nil where
// it goes on.
func (s *Server) stoppedAt(ctx context.Context, g *Grant, sess browser.Session, page browser.Page, step, ran int) map[string]any {
	var res map[string]any
	if code, why := grantAllowed(g, page.URL); code != "" {
		// A step took the browser off the grant's sites: it stops
		// there, and the page reached is not read.
		res = browserRefusal(code, fmt.Sprintf("after step %d, %s", step, why), true)
	} else if page.Refused != "" && !chromeSess(sess) {
		// The site answered a step with a refusal: the route stops there.
		res = refusedBySite(s.recordRefused(ctx, g, page), true)
	} else {
		return nil
	}
	res["structuredContent"].(map[string]any)["steps_run"] = ran
	return res
}

// ranOr is the state of a call that stopped after ran of its steps, with
// nothing known to be sent by the one it stopped at.
func ranOr(ran int) string {
	if ran > 0 {
		return OpDone
	}
	return OpNotSent
}
