package planque

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/logerr"
)

// A signed-out connection whose person said yes to a new sign-in has two states at once: signed out, which is what it is to
// everybody, and a sign-in on its way, which only the device that makes it follows. The yes connects nothing. Until the new
// sign-in is confirmed nothing goes through the connection (signedOut), every list says it's signed out (statusListed), and
// whichever way the new sign-in ends unfinished, the connection goes back to what it was (backToSignedOut), with its tools, its
// Card, its account and the button to sign in again.

// SignedOutOf is what a new sign-in replaces on a signed-out connection before it's confirmed.
type SignedOutOf struct {
	Connector     *ConnectorState `json:"connector,omitempty"`
	Account       string          `json:"account,omitempty"`
	AccountName   string          `json:"account_name,omitempty"`
	AccountLive   *bool           `json:"account_live,omitempty"`
	GrantedScopes []string        `json:"granted_scopes,omitempty"`
}

// signingInAgain says g is signed out, and a new sign-in that its person said yes to isn't done yet.
func (g *Grant) signingInAgain() bool {
	return g.Reconnect && (g.Status == StatusApproved || g.Status == StatusSignedIn)
}

// statusListed is g's status as every list says it: signed out until a new sign-in is done. The grant's own answer goes by
// statusSaid, which the device that makes the sign-in follows step by step.
func (g *Grant) statusListed() string {
	if g.signingInAgain() {
		return StatusNeedsReconnect
	}
	return g.statusSaid()
}

// signInEnds is when a sign-in that was approved must be back from its page: zero when it has no such end. One that a
// signed-out connection's yes began before its end was kept has it from that yes.
func (g *Grant) signInEnds() time.Time {
	if g.HeldUntil.IsZero() && g.Reconnect && g.Approval != nil && !g.Approval.ApprovedAt.IsZero() {
		return g.Approval.ApprovedAt.Add(signInTTL)
	}
	return g.HeldUntil
}

// signedOutOf is the provider's side of the sign-in that a managed connection is signed out of: never a new one's that isn't
// confirmed, whose account nobody showed to be this connection's. nil for a connection with no provider, or never signed in.
func (g *Grant) signedOutOf() *ConnectorState {
	if g.Request.Connector == nil {
		return nil
	}
	if g.SignedOutOf != nil && g.SignedOutOf.Connector != nil {
		return g.SignedOutOf.Connector
	}
	if g.Connector == nil {
		return nil
	}
	if bound := g.Request.Connector.Account; bound != "" && bound != g.Connector.Account {
		// A new sign-in took its place before SignedOutOf was kept. The tools were approved for the account in the request, and
		// ReconnectName is its name.
		return &ConnectorState{User: g.Connector.User, Account: bound, AccountName: g.ReconnectName}
	}
	return g.Connector
}

// keepSignedOut keeps what g is signed out of, before a new sign-in replaces it. A second one keeps what the first kept.
func (g *Grant) keepSignedOut() {
	if g.SignedOutOf == nil {
		g.SignedOutOf = &SignedOutOf{Connector: g.signedOutOf(), Account: g.Account, AccountName: g.AccountName, AccountLive: g.AccountLive, GrantedScopes: g.GrantedScopes}
	}
}

// backToSignedOut ends g's new sign-in, which wasn't confirmed: g is signed out as it was. What the new one holds at its vendor
// is the caller's to give back first (endNewSignIn).
func (g *Grant) backToSignedOut() {
	was := g.signedOutOf()
	if o := g.SignedOutOf; o != nil {
		g.Account, g.AccountName, g.AccountLive, g.GrantedScopes = o.Account, o.AccountName, o.AccountLive, o.GrantedScopes
	}
	if was != nil {
		g.Connector = was
	}
	askedWordsBack(g)
	g.Status, g.Reconnect, g.FreshFrom, g.ReconnectName, g.SignedOutOf = StatusNeedsReconnect, false, "", "", nil
	g.HeldUntil, g.ConfirmHash, g.ConfirmBy, g.Picking = time.Time{}, "", time.Time{}, nil
}

// signedInAgain is g's new sign-in done: what the connection knows of its app's tools goes over to it.
func (g *Grant) signedInAgain() {
	if was := g.signedOutOf(); was != nil && g.Connector != nil {
		g.Connector.Tools = was.Tools
	}
	g.SignedOutOf = nil
}

// newSignIn is g as its unfinished new sign-in alone, for giving that back: the events that g's app sends stay asked for.
func (g *Grant) newSignIn() *Grant {
	n := *g
	n.TriggerIDs = nil
	if g.Connector != nil {
		c := *g.Connector
		n.Connector = &c
	}
	return &n
}

// endNewSignIn gives back what g's unfinished new sign-in holds, and saves g signed out as it was. An error changes nothing.
func (s *Server) endNewSignIn(ctx context.Context, g *Grant, what string) error {
	was := *g
	if err := s.giveBackNewSignIn(ctx, g); err != nil {
		return err
	}
	g.backToSignedOut()
	g.event(s.now(), what)
	if err := s.saveGrant(ctx, g); err != nil {
		*g = was
		return err
	}
	return nil
}

func (s *Server) giveBackNewSignIn(ctx context.Context, g *Grant) error {
	n := g.newSignIn()
	if g.Status == StatusSignedIn {
		return s.revokeNow(ctx, n)
	}
	if n.Connector == nil {
		return nil // a vendor's own holds nothing until its page is back
	}
	err := s.checkConnector(ctx, n)
	if err == nil {
		// Finished at the provider, and never back here: another connection may be on that very account.
		return s.revokeNow(ctx, n)
	}
	if !errors.Is(err, connector.ErrAccount) && !errors.Is(err, connector.ErrAccountGone) {
		return err
	}
	// Nobody signed in to it, so no other connection rests on it: it's taken away, and a page finished later connects nothing.
	return s.revokeConnector(ctx, n)
}

// signInFailed is a sign-in that came back from its vendor and can't be kept: a first one fails the grant, and a new one of a
// signed-out connection leaves it signed out.
func (s *Server) signInFailed(ctx context.Context, g *Grant, reason string) {
	if !g.Reconnect {
		_ = s.failGrant(ctx, g, reason)
		return
	}
	g.backToSignedOut()
	g.event(s.now(), reason+"; still waiting for the owner to sign in again")
	if err := s.saveGrant(ctx, g); err != nil {
		s.log().WarnContext(ctx, "a sign-in that failed isn't saved", slog.String("grant", g.ID), logerr.Err(err))
	}
}

// confirmsAgain says a, signed while g's vendor sign-in waits for its confirm, is from the device that approved it, over words
// that name the account it's in: the sign-in is kept, and that device gets a new code.
func (g *Grant) confirmsAgain(a Approval, now time.Time) bool {
	return g.Status == StatusSignedIn && g.Account != "" && a.Text != "" && a.Text == namesAccount(g, a.Lang) &&
		g.Approval != nil && g.Approval.SameSigner(a) && now.Before(g.ConfirmBy) &&
		(picked(g) == nil || g.Picking != nil && len(g.Picking.Files) > 0)
}

// goesOnWith says that a, another yes while g's new sign-in is under way, goes on with that sign-in: the same device's, for the
// same kind of sign-in (fresh: to an account that nothing is compared with). Any other yes starts its own.
func (g *Grant) goesOnWith(a Approval, fresh bool, now time.Time) bool {
	if g.Request.Connector == nil {
		return g.confirmsAgain(a, now)
	}
	return g.Approval != nil && g.Approval.SameSigner(a) && fresh == (g.FreshFrom != "")
}
