package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
)

// readyWordsMost is the most a ready answer's words carry: KIFF gives the taf
// that much of them whole.
const readyWordsMost = 2000

// readyCall says, before anybody is asked about a browse_act call, every fault
// the page's kept read already shows in it, each step's at once, so the taf's
// next call is whole and its person's one yes is for that very call. It's the
// press's own check (browser.Matches, orderAsk) run on the read's kept
// structure, and one more that a yes needs: a press that sends a form the read
// gives a mark for, and that the step doesn't name, would have its send held
// and asked of the person again after their yes. A call that names no read, a
// read with several showings that names none, or a read that isn't kept or
// was kept with no structure, can't be checked whole, and would be refused
// after the yes: it's asked to read the page again. "" where the call is none
// of those, isn't given, or isn't browse_act, in the owner's Chrome, or with a
// browser that doesn't tell the taf what a press needs: then the call goes on
// as today, and the browser checks it at the press. It reads only what
// planque kept, writes nothing, and never logs the call's arguments.
func (s *Server) readyCall(ctx context.Context, g *Grant, params json.RawMessage) (code, words string) {
	var q struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(params) == 0 || json.Unmarshal(params, &q) != nil || q.Name == "" {
		return "", ""
	}
	i := slices.IndexFunc(g.Tools, func(t GrantedTool) bool { return t.Name == q.Name })
	if i < 0 || g.Tools[i].Tool != browseAct || chromeGrant(g) {
		return "", ""
	}
	// Only where the taf was shown what a press needs (asksOfOrders).
	if state, n := s.workerState(ctx); state != workerCurrent || n < browser.OrderFactsContract {
		return "", ""
	}
	var a struct {
		Read  string         `json:"read"`
		Steps []browser.Step `json:"steps"`
	}
	if len(q.Arguments) == 0 || json.Unmarshal(q.Arguments, &a) != nil {
		// Past what KIFF sends whole, the name comes alone: as today.
		return "", ""
	}
	read, showing := cutShowing(a.Read)
	r, err := s.shownNamed(ctx, g, read, showing)
	if err != nil {
		s.log().WarnContext(ctx, "ready: read not read", slog.String("grant", g.ID), logerr.Err(err))
		return "", ""
	}
	if r == nil || r.Page == nil {
		return browser.CodePageChanged, "Not asked and not made: the page's read this call names isn't one planque can check whole (none named, one not kept, or one of several shown with no showing named), so a yes to it couldn't be sent. Read the page again with " + s.openToolName(ctx, g) + ", and send the call on that read, its read_id whole."
	}
	var faults []string
	for n, st := range a.Steps {
		if c, why := stepOnRead(*r.Page, r.Salt, st); c != "" {
			if code == "" {
				code = c
			}
			faults = append(faults, fmt.Sprintf("step %d: %s", n+1, why))
		}
	}
	if c, why := orderAsk(a.Steps, "asked"); c != "" {
		if code == "" {
			code = c
		}
		faults = append(faults, why)
	}
	if code == "" {
		return "", ""
	}
	words = "Not asked and not made: " + strings.Join(faults, "; ") + ". Send the call again with every step as the read gives it, and your person is asked once, about that very call."
	if utf8.RuneCountInString(words) > readyWordsMost {
		words = string([]rune(words)[:readyWordsMost-1]) + "…"
	}
	return code, words
}

// stepOnRead is the press's own check of st on page, a read's kept structure
// whose labels that may be a person's are digests under salt, and the form a
// yes needs named: its code and words, or "".
func stepOnRead(page browser.Page, salt string, st browser.Step) (code, why string) {
	ref := st.Ref()
	said := st
	digested := ""
	// Which labels are digests is the kept field's own rule (personalLabel, on its kind and whether it's personal), never a
	// sign a page could write.
	for _, f := range page.Fields {
		if f.Ref == ref && personalLabel(f) && strings.TrimSpace(f.Label) != "" && st.Label != "" {
			said.Label, digested = labelDigest(salt, st.Label), f.Label
		}
	}
	if code, why = browser.Matches(page, said); code != "" {
		if digested != "" {
			// A label kept as a digest is never said back: the step's own
			// words stand where Matches quotes it.
			why = strings.ReplaceAll(why, strconv.Quote(said.Label), strconv.Quote(st.Label))
			if strings.Contains(why, digested) {
				why = ref + " isn't as the step says on this page: give it the label, submits and form the read gives it"
			}
		}
		return code, why
	}
	if len(st.Form) > 0 {
		return "", ""
	}
	// A press that sends a form the read marks, with the form unnamed: its
	// send would be the page's own, held after the yes and asked again. Only
	// where a step could name it: a mark with no host can't be (namedForm).
	for _, c := range page.Controls {
		if c.Ref == ref && namedForm(c.Form) && (st.Click != "" && browser.ControlSubmits(c) || st.Press != "" && st.Key == "Enter") {
			return browser.CodeFormMismatch, fmt.Sprintf("%s sends its form: say form as the read gives it, so the send goes on your person's yes", ref)
		}
	}
	for _, f := range page.Fields {
		enter := st.Press != "" && st.Key == "Enter" || st.Fill != "" && st.Keys && strings.ContainsAny(st.Value, "\r\n") && f.Kind != "textarea"
		if f.Ref == ref && namedForm(f.Form) && enter {
			return browser.CodeFormMismatch, fmt.Sprintf("%s sends its form on Enter: say form as the read gives it, so the send goes on your person's yes", ref)
		}
	}
	return "", ""
}

// namedForm says a step could name mark: there is one, and it isn't a mark
// whose host can't be read (its address isn't https, or can't be read), which
// browser.Matches refuses in any step.
func namedForm(mark *browser.FormMark) bool {
	return mark != nil && !(mark.HostOnly() && mark.Host == "")
}
