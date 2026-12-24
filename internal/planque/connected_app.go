package planque

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

// An app that's connected is used for the next job on it: a request for a new sign-in or key is answered with what the person
// it's for has connected already, whichever way, before anybody is asked for anything. They read which one it uses on the
// card, choose where there are several, and a new one is theirs to ask for (new_sign_in).
//
// It's told only of connections that the same person approved. An account can be shared: somebody else's isn't named, and never
// serves another person's taf by this. An asker that doesn't say who it's for, and an app planque isn't sure of, are answered
// as if nothing were connected.

// forWhom goes with every request for a connection.
type forWhom struct {
	// Person is who the taf is set up for, by their KIFF subject, as the agents runtime's runner names them (never the model).
	Person string `json:"person"`
	// NewSignIn asks for a sign-in or key of its own although the app is connected: their word.
	NewSignIn bool `json:"new_sign_in"`
}

// sameApp says whether two requests are for one app: at the same address, or by the name of the app that planque knows both by.
func (s *Server) sameApp(a, b *Grant) bool {
	if a.Request.Kind == KindBrowser || b.Request.Kind == KindBrowser || isTelegram(a) || isTelegram(b) {
		return false
	}
	switch x, y := a.Request, b.Request; {
	case x.API != nil && y.API != nil && sameServer(x.API.Base, y.API.Base):
		return true
	case x.API == nil && y.API == nil && x.Connector == nil && y.Connector == nil && sameServer(x.Server, y.Server):
		return true
	}
	name := s.guideOf(a)
	return name != "" && name == s.guideOf(b)
}

// connectedFor are the connections that person approved to the app want is for and that work now, one for each sign-in or key,
// the latest first.
func (s *Server) connectedFor(ctx context.Context, tenant, person string, want *Grant) ([]*Grant, error) {
	if person == "" {
		return nil, nil
	}
	items, err := s.liveGrants(ctx, tenant)
	if err != nil {
		return nil, err
	}
	never, err := s.neverUsedAccounts(ctx, tenant)
	if err != nil {
		return nil, err
	}
	var out []*Grant
	for _, it := range items {
		var g Grant
		if json.Unmarshal(it.Doc, &g) != nil || !s.sameApp(want, &g) {
			continue
		}
		// The index finds it, and its own record says how it stands.
		now, err := s.loadGrant(ctx, tenant, g.ID)
		if err != nil || now.Status != StatusConnected || !now.SignedIn || now.Approval == nil || now.Approval.Subject != person || moneyAccountOf(now) != "" {
			continue
		}
		// A managed app's own sign-in is found, or passed over for what it can't do, before this (heldSignIn).
		if c := now.Connector; c != nil && (want.Request.Connector != nil || c.Account == "" || never[c.Account]) {
			continue
		}
		out = append(out, now)
	}
	slices.SortStableFunc(out, func(a, b *Grant) int { return strings.Compare(b.Request.CreatedAt, a.Request.CreatedAt) })
	seen := map[string]bool{}
	return slices.DeleteFunc(out, func(g *Grant) bool {
		by := tokenOwner(g)
		if g.Connector != nil {
			by = g.Connector.Account
		}
		was := seen[by]
		seen[by] = true
		return was
	}), nil
}

// alreadyConnected is the answer to a request for a new sign-in or key, for an app that its person has connected, or nil.
func (s *Server) alreadyConnected(ctx context.Context, tenant, person string, want *Grant) (*toolRefusal, error) {
	has, err := s.connectedFor(ctx, tenant, person, want)
	if err != nil || len(has) == 0 {
		return nil, err
	}
	rows := make([]string, 0, len(has))
	for _, g := range has {
		how := "by a sign-in"
		if g.Request.Kind == KindAPIKey {
			how = "by a key"
		}
		row := `reuse "` + g.ID + `": ` + vendorName(g) + ", " + how
		if a := accountLabel(g); a != "" {
			row += ", account " + a
		}
		if w := modeWords[g.mode()]; w != "" {
			row += ", mode: " + w
		}
		if n := label(g.Request.AgentName); n != "" {
			row += ", used by " + n
		}
		rows = append(rows, "- "+row)
	}
	which := "Ask again with it: "
	if len(has) > 1 {
		which = "Ask them which, then ask again with it: "
	}
	return &toolRefusal{Code: CodeCoachRequest, Field: "reuse", Want: has[0].ID, Msg: "nothing is asked for yet: the person this is for has connected this app already, so they give no new sign-in or key.\n" +
		strings.Join(rows, "\n") + "\n" + which + "request {reuse}, with tools as that connection has them. " +
		"Ask again with new_sign_in: true only where they want another account at the app, or none of these can do the job, and tell them which it is."}, nil
}
