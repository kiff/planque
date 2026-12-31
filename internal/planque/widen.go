package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/openapi"
)

// A taf has one connection on a sign-in or key. A change that needs one more tool adds it there (setTools): its person says yes
// to the one new thing, and nothing they gave is asked for again. A second connection on the same sign-in or key would ask for
// each tool of the first once more, and its Card would show each line twice.

// signInOf names the sign-in or key g uses, the same for every connection on it.
func signInOf(g *Grant) string {
	if g.Connector != nil {
		return g.Connector.Account
	}
	return tokenOwner(g)
}

// takesMore says tools can be added to g: it's connected, also while an earlier addition waits for its yes.
func (g *Grant) takesMore() bool {
	return g.SignedIn && g.Request.Browser == nil && (g.Status == StatusConnected || g.Status == StatusPending && g.Connected != nil)
}

// ownConnection is the connection agent has already on the sign-in or key of from, that me may add tools to, or nil. Of two,
// which an account from before may hold, it's the one with more tools: the change adds the least there.
func (s *Server) ownConnection(ctx context.Context, tenant string, me kiff.Me, agent string, from *Grant) (*Grant, error) {
	if agent == "" {
		return nil, nil
	}
	items, err := s.liveGrants(ctx, tenant)
	if err != nil {
		return nil, err
	}
	var own *Grant
	for _, it := range items {
		var g Grant
		if json.Unmarshal(it.Doc, &g) != nil || g.Request.Agent != agent || signInOf(&g) != signInOf(from) {
			continue
		}
		// The index finds it, and its own record says how it stands.
		now, err := s.loadGrant(ctx, tenant, g.ID)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !now.takesMore() || !mayAct(me, now) {
			continue
		}
		if own == nil || len(now.holds()) > len(own.holds()) {
			own = now
		}
	}
	return own, nil
}

// addsToOwn refuses a second connection for a taf on a sign-in or key it uses already, and says which one to add to. It has
// answered when it's true.
func (s *Server) addsToOwn(w http.ResponseWriter, r *http.Request, tenant string, me kiff.Me, agent string, from *Grant, asked []ToolRequest) bool {
	if s.stripeRefundsFor(tenant) && stripeRefundsGrant(from) && asksStripeRefund(asked) {
		return false // planque's own refund is a connection of its own (setTools says so)
	}
	own, err := s.ownConnection(r.Context(), tenant, me, agent, from)
	if err != nil {
		s.fail(w, r, err)
		return true
	}
	if own == nil || !own.roomFor(asked) {
		return false
	}
	writeRefusal(w, &toolRefusal{Code: CodeCoachRequest, Field: "grant", Want: own.ID, Msg: "nothing is asked for: this taf uses that sign-in or key already, on its connection " + own.ID +
		", and a second one would ask its person again for what they gave. " + own.howToAdd()})
	return true
}

// holds are the tools g works with: while more wait for their yes, those it had before.
func (g *Grant) holds() []ToolRequest {
	if g.Status == StatusConnected {
		return g.Request.Tools
	}
	return g.Connected
}

// roomFor says g takes what's new of asked: a connection has at most maxTools, and past that a second one is the way on.
func (g *Grant) roomFor(asked []ToolRequest) bool {
	more := 1
	if len(asked) > 0 {
		more = len(slices.DeleteFunc(slices.Clone(asked), func(t ToolRequest) bool {
			return slices.ContainsFunc(g.holds(), func(h ToolRequest) bool { return alreadyDoes(h, t) })
		}))
	}
	return len(g.holds())+more <= maxTools
}

// howToAdd says how a tool is added to g, and what it has.
func (g *Grant) howToAdd() string {
	has := make([]string, 0, len(g.holds()))
	for _, t := range g.holds() {
		has = append(has, toolTitle(t))
	}
	return "Add only what's new: tools {grant: \"" + g.ID + "\", tools}. It has: " + strings.Join(has, "; ") + ". Those stay as they are, on the taf's Card too"
}

// alreadyDoes says a tool that's there does all t would: the same tool of the app, held to the same values, taking each of its
// arguments and saying the same amount and record.
func alreadyDoes(has, t ToolRequest) bool {
	if has.Tool != t.Tool || has.SetupReads != t.SetupReads || has.AmountArg != t.AmountArg || has.AmountPath != t.AmountPath || has.ResourceArg != t.ResourceArg {
		return false
	}
	if t.AmountUnit != "" && has.AmountUnit != t.AmountUnit || t.AmountScale != nil && (has.AmountScale == nil || *has.AmountScale != *t.AmountScale) {
		return false
	}
	if has.narrowed() != t.narrowed() || !maps.EqualFunc(has.Fixed, t.Fixed, func(a, b json.RawMessage) bool { return sameJSON(a, b) }) {
		return false
	}
	for _, a := range t.Arguments {
		if !slices.ContainsFunc(slices.Collect(maps.Values(has.Arguments)), func(h Argument) bool { return h.Path == a.Path }) {
			return false
		}
	}
	return true
}

// hadAlready refuses the tools of an addition that the connection has, all in one answer, or nil.
func hadAlready(has, asked []ToolRequest, id string) *toolRefusal {
	var said []string
	for _, t := range asked {
		name := cmp.Or(t.Name, toolKey(t.Tool, id))
		if slices.ContainsFunc(has, func(h ToolRequest) bool { return h.Name == name || alreadyDoes(h, t) }) {
			said = append(said, name)
		}
	}
	if len(said) == 0 {
		return nil
	}
	return &toolRefusal{Tool: said[0], Field: "tools", Want: "only the tools to add",
		Msg: "this grant already has " + strings.Join(said, ", ") + ": send only the tools to add; what it has stays as it is"}
}

// listedNow is what g's own server lists now, for a connection that kept no list: it was asked for with its tools at once.
func (s *Server) listedNow(ctx context.Context, g *Grant) ([]CatalogTool, error) {
	listed, _, err := s.signedInVendorTools(ctx, g)
	if err != nil {
		return nil, err
	}
	return catalogOf(listed, s.mcpReads(ctx, g, listed), s.mcpLookups(ctx, g, listed), s.mcpKinds(ctx, g, listed)), nil
}

// widenAPI is the description g's operations are held to, with those tools need and it lacks: a big API's holds only the
// operations asked for. They're read as for a new connection on this key (apiNow). What g has keeps the description its
// person signed, and each one that's new says which it was read from, where the vendor's has changed since.
func (s *Server) widenAPI(ctx context.Context, g *Grant, has, tools []ToolRequest) (snap *openapi.Snapshot, more bool, unread *toolRefusal, err error) {
	if snap, err = s.loadSnapshot(ctx, g.Tenant, g.ID); err != nil {
		return nil, false, nil, err
	}
	// One read for an addition that nobody approved is read again: its person signs what the vendor says now.
	snap.Operations = slices.DeleteFunc(snap.Operations, func(op openapi.Operation) bool {
		return op.From != "" && !slices.ContainsFunc(has, func(h ToolRequest) bool { return h.Tool == op.Name })
	})
	lacks := slices.DeleteFunc(slices.Clone(tools), func(t ToolRequest) bool { return operationOf(snap, t.Tool) >= 0 })
	if len(lacks) == 0 || !readsAgain(g) {
		return snap, false, nil, nil
	}
	_, now, unread := s.apiNow(ctx, g, lacks)
	if unread != nil {
		return snap, false, unread, nil
	}
	for _, t := range lacks {
		i := operationOf(now, t.Tool)
		if i < 0 || operationOf(snap, t.Tool) >= 0 {
			continue
		}
		op := now.Operations[i]
		if now.Digest != snap.Digest {
			op.From = now.Digest
		}
		snap.Operations = append(snap.Operations, op)
		more = true
	}
	return snap, more, nil, nil
}

// markDescription sets which reading of an API's description each tool is held to, where it isn't its connection's own: its
// person signs it with the tool. What the asking agent sent is replaced, never kept.
func markDescription(snap *openapi.Snapshot, tools []ToolRequest) {
	for i := range tools {
		tools[i].DescriptionSHA256 = ""
		if snap == nil {
			continue
		}
		if j := operationOf(snap, tools[i].Tool); j >= 0 {
			tools[i].DescriptionSHA256 = snap.Operations[j].From
		}
	}
}
