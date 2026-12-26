package planque

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/kiff"
)

// An app that's connected is used for the next job on it: a request for a new sign-in or key is answered with what the person
// it's for has connected already, whichever way, before anybody is asked for anything. They read which one it uses on the
// card, choose where there are several, and a new one is theirs to ask for (new_sign_in).
//
// It's told only of sign-ins and keys that the same person gave. An account can be shared: somebody else's isn't named, and never
// serves another person's taf by this. An asker that doesn't say who it's for, and an app planque isn't sure of, are answered
// as if nothing were connected.

// forWhom goes with every request for a connection.
type forWhom struct {
	// Person is who the taf is set up for, by their KIFF subject, as the agents runtime's runner names them (never the model).
	Person string `json:"person"`
	// NewSignIn asks for a sign-in or key of its own although the app is connected: their word.
	NewSignIn bool `json:"new_sign_in"`
}

// CodeNotTheirSignIn: a taf would change something through a sign-in that somebody else on the account made.
const CodeNotTheirSignIn = "not_their_sign_in"

var errNotTheirSignIn = errors.New("this lets a taf change things through a sign-in or key that somebody else on the account gave: only they can approve it, and nothing was granted")

// signedInBy is who gave g's sign-in or key, "" where that isn't known: on a record from before it was kept, who approved the
// connection, and for one that uses another's, nobody.
func (g *Grant) signedInBy() string {
	if g.SignedInBy != "" || g.Request.Reuse != "" || g.Approval == nil {
		return g.SignedInBy
	}
	return g.Approval.Subject
}

// isSomebodyElses says g's sign-in or key was given by another person than this one, where both are known.
func (g *Grant) isSomebodyElses(person string) bool {
	by := g.signedInBy()
	return person != "" && by != "" && by != person
}

// waitsForItsPerson says a's yes isn't enough for g: it uses a sign-in or key that somebody else gave, and has a tool that does
// more than look. Whose it is decides what a taf may change with it. Where that isn't known, it's as it was.
func (g *Grant) waitsForItsPerson(a Approval) bool {
	return g.Request.Reuse != "" && g.SignedInBy != "" && a.Subject != g.SignedInBy && g.changes()
}

// changes says whether g has a tool that does more than look.
func (g *Grant) changes() bool { return changing(g.Request.Tools) }

func changing(tools []ToolRequest) bool {
	return slices.ContainsFunc(tools, func(t ToolRequest) bool { return !t.ReadOnly })
}

// reuseNamesTools answers a request that uses g's sign-in or key again and names no tool. There's nothing to connect first: its
// person is signed in, so a card for it would ask for a sign-in that nobody makes, and a yes would connect nothing.
func reuseNamesTools(g *Grant) *toolRefusal {
	where := "read grant " + g.ID + "'s catalog, which is what its app lists now"
	if g.Request.API != nil {
		where = "describe the API at " + g.Request.API.URL
	}
	return &toolRefusal{Code: CodeCoachRequest, Field: "tools", Want: "every tool the job needs",
		Msg: "nothing is asked for yet: they're signed in there already, so there's nothing to connect first. Name every tool the job needs in the request itself, any of the app's, for one yes: " + where + ", then ask again with reuse and tools"}
}

// onlyLooked says g would be the first to do more than look through a sign-in or key: no connection on that one was ever
// approved with such a tool, an ended one included.
func (s *Server) onlyLooked(ctx context.Context, g *Grant) (bool, error) {
	if !g.changes() {
		return false, nil
	}
	all, err := s.accountGrants(ctx, g.Tenant)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(all, func(o *Grant) bool {
		return o.ID != g.ID && tokenOwner(o) == tokenOwner(g) && o.Approval != nil && o.changes()
	}), nil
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
		if err != nil || now.Status != StatusConnected || !now.SignedIn || now.signedInBy() != person || moneyAccountOf(now) != "" {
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
func (s *Server) alreadyConnected(ctx context.Context, tenant string, me kiff.Me, person string, want *Grant) (*toolRefusal, error) {
	has, err := s.connectedFor(ctx, tenant, person, want)
	if err != nil || len(has) == 0 {
		return nil, err
	}
	rows := make([]string, 0, len(has))
	for _, g := range has {
		// The taf's own on it takes what's new: it isn't used again beside itself (addsToOwn).
		own, err := s.ownConnection(ctx, tenant, me, want.Request.Agent, g)
		if err != nil {
			return nil, err
		}
		if own != nil {
			g = own
		}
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
		if own != nil {
			row = strings.Replace(row, "reuse ", "add to ", 1) + ", this taf's own. " + own.howToAdd()
		} else if n := label(g.Request.AgentName); n != "" {
			row += ", used by " + n
		}
		rows = append(rows, "- "+row)
	}
	which := "Ask again with it: "
	if len(has) > 1 {
		which = "Ask them which, then ask again with it: "
	}
	return &toolRefusal{Code: CodeCoachRequest, Field: "reuse", Want: has[0].ID, Msg: "nothing is asked for yet: the person this is for has connected this app already, so they give no new sign-in or key.\n" +
		strings.Join(rows, "\n") + "\n" + which + "for one to reuse, request {reuse}, with every tool this job needs: any of the app's, whichever that connection has. " +
		"Ask again with new_sign_in: true only where they want another account at the app, or none of these can do the job, and tell them which it is."}, nil
}
