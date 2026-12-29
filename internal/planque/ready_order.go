package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
)

// readyOrder says, before anybody is asked about a browse_act call, what the
// page's read already knows that its steps don't say: a press that may place an
// order, said otherwise than the read shows it or not said, and one said where
// the read marks none. Every such step is named at once, so the next call is
// whole and the person's one yes is for that very press. "" where the call is
// none of those, isn't given, or its read isn't kept or says nothing of orders:
// then the call goes on as it does today, and the browser checks it again at
// the press. It reads only what planque kept of the read, and writes nothing.
func (s *Server) readyOrder(ctx context.Context, g *Grant, params json.RawMessage) (code, words string) {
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
	// Only where the taf was shown what such a press has to say (asksOfOrders).
	if state, n := s.workerState(ctx); state != workerCurrent || n < browser.OrderFactsContract {
		return "", ""
	}
	var a struct {
		Read  string         `json:"read"`
		Steps []browser.Step `json:"steps"`
	}
	if json.Unmarshal(q.Arguments, &a) != nil {
		return "", ""
	}
	read, showing := cutShowing(a.Read)
	r, err := s.shownNamed(ctx, g, read, showing)
	if err != nil {
		s.log().WarnContext(ctx, "ready: read not read", slog.String("grant", g.ID), logerr.Err(err))
		return "", ""
	}
	if r == nil || !r.Orders {
		return "", ""
	}
	var faults []string
	for n, st := range a.Steps {
		part := r.part(st.Ref())
		if part.Kind == "" {
			continue
		}
		want := ""
		switch {
		case st.Click != "":
			want = part.Click
		case entersPart(st, part):
			want = part.Enter
		}
		switch said := r.orderSaid(st.MayOrder, st.SavedWay); {
		case said == want:
		case want == "":
			faults = append(faults, fmt.Sprintf("step %d (%s) may place no order on this page: leave may_place_an_order and saved_way_to_pay out", n+1, st.Ref()))
		default:
			faults = append(faults, fmt.Sprintf("step %d (%s) may place an order: say may_place_an_order, and saved_way_to_pay where the read says it, exactly as the read gives them for %s", n+1, st.Ref(), st.Ref()))
		}
	}
	if len(faults) == 0 {
		return "", ""
	}
	return browser.CodeMayOrder, "Not asked and not made: " + strings.Join(faults, "; ") + ". Send the call again with each step as the read shows it, and your person is asked about that press."
}

// entersPart says st presses part by Enter: a key it sends, or a line break typed
// key by key into a field that isn't one for text (browser's own rule).
func entersPart(st browser.Step, part shownPart) bool {
	if st.Press != "" {
		return st.Key == "Enter"
	}
	return st.Fill != "" && st.Keys && strings.ContainsAny(st.Value, "\r\n") && part.Kind != "textarea"
}
