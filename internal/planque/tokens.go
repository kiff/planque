package planque

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/store"
)

type mcpTool = mcp.Tool

// refreshEarly refreshes a token this long before it expires.
const refreshEarly = time.Minute

// refreshLease is how long one refresher holds the token record.
const refreshLease = 20 * time.Second

// tokenOwner is the grant whose token record g uses: its own, or, for a
// grant that reuses another's sign-in (kiff/planque#36), that one's.
func tokenOwner(g *Grant) string {
	if g.TokenOf != "" {
		return g.TokenOf
	}
	return g.ID
}

func tokenBinding(g *Grant) map[string]string {
	return map[string]string{"tenant": g.Tenant, "grant": tokenOwner(g), "kind": "token"}
}

// storeToken seals tok for g. With prev, only if the record is still at
// that version; without, only if there is none.
func (s *Server) storeToken(ctx context.Context, g *Grant, tok oauth.Token, prev *int64) error {
	if moneyAccountOf(g) != "" {
		return errMoneyAccount
	}
	b, _ := json.Marshal(tok)
	sealed, err := s.Sealer.Seal(ctx, b, tokenBinding(g))
	clear(b)
	if err != nil {
		return fmt.Errorf("sealing the token: %w", err)
	}
	it := store.Item{PK: tenantPK(g.Tenant), SK: skToken(tokenOwner(g)), Ver: 1}
	c := store.Cond{NotExists: true}
	if prev != nil {
		it.Ver, c = *prev+1, store.Cond{Ver: prev}
	}
	if err := s.putToken(ctx, it, tokenRecord{Sealed: sealed, Expiry: tok.Expiry}, c); err != nil {
		return fmt.Errorf("writing the token: %w", err)
	}
	return nil
}

// putToken writes a token's record, and writes it again when the store's answer was lost: the store never resends a write,
// which may have landed, and a sign-in lost so is one its person has to do again. Each sealed token is like no other, so
// what's there tells whether the write landed.
func (s *Server) putToken(ctx context.Context, it store.Item, rec tokenRecord, c store.Cond) error {
	err := putDoc(ctx, s.KV, it, rec, c)
	var answered *awsapi.Error
	if err == nil || errors.Is(err, store.ErrCondition) || errors.As(err, &answered) && answered.Status < 500 || ctx.Err() != nil {
		return err
	}
	landed := func() bool {
		var there tokenRecord
		_, err := getDoc(ctx, s.KV, it.PK, it.SK, &there)
		return err == nil && bytes.Equal(there.Sealed, rec.Sealed)
	}
	if landed() {
		return nil
	}
	if err := putDoc(ctx, s.KV, it, rec, c); err != nil && !landed() {
		return err
	}
	return nil
}

func (s *Server) openToken(ctx context.Context, g *Grant) (oauth.Token, store.Item, error) {
	if g.Request.Connector != nil {
		err := s.checkConnector(ctx, g)
		return oauth.Token{}, store.Item{}, err
	}
	var rec tokenRecord
	it, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skToken(tokenOwner(g)), &rec)
	if err != nil {
		return oauth.Token{}, it, err
	}
	b, err := s.Sealer.Open(ctx, rec.Sealed, tokenBinding(g))
	if err != nil {
		return oauth.Token{}, it, err
	}
	var tok oauth.Token
	err = json.Unmarshal(b, &tok)
	clear(b)
	tok.Expiry = rec.Expiry // the record's, which storeToken writes with the token
	return tok, it, err
}

// dropToken deletes g's own token. A grant that reuses another's sign-in
// only lets go of it: the token stays that grant's.
func (s *Server) dropToken(ctx context.Context, g *Grant) {
	if g.TokenOf != "" {
		return
	}
	_, _, _ = s.KV.Delete(ctx, tenantPK(g.Tenant), skToken(g.ID))
}

func renewalBinding(g *Grant) map[string]string {
	return map[string]string{"tenant": g.Tenant, "grant": g.ID, "kind": "renewal"}
}

// storeRenewal seals the token of g's new sign-in apart from the one in use,
// which it replaces only once the approving device confirms it.
func (s *Server) storeRenewal(ctx context.Context, g *Grant, tok oauth.Token) error {
	if moneyAccountOf(g) != "" {
		return errMoneyAccount
	}
	b, _ := json.Marshal(tok)
	sealed, err := s.Sealer.Seal(ctx, b, renewalBinding(g))
	clear(b)
	if err != nil {
		return err
	}
	return putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skRenewal(g.ID), Ver: 1}, tokenRecord{Sealed: sealed, Expiry: tok.Expiry}, store.Cond{})
}

func (s *Server) openRenewal(ctx context.Context, g *Grant) (oauth.Token, error) {
	var rec tokenRecord
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skRenewal(g.ID), &rec); err != nil {
		return oauth.Token{}, err
	}
	b, err := s.Sealer.Open(ctx, rec.Sealed, renewalBinding(g))
	if err != nil {
		return oauth.Token{}, err
	}
	var tok oauth.Token
	err = json.Unmarshal(b, &tok)
	clear(b)
	tok.Expiry = rec.Expiry
	return tok, err
}

// revokeAt revokes tok's refresh and access tokens at g's vendor, as the
// client that holds them (clientID).
func (s *Server) revokeAt(ctx context.Context, g *Grant, clientID string, tok oauth.Token) error {
	c := *g
	c.ClientID = clientID
	for _, t := range []struct{ tok, hint string }{{tok.Refresh, "refresh_token"}, {tok.Access, "access_token"}} {
		if t.tok == "" {
			continue
		}
		if err := s.revokeToken(ctx, &c, t.tok, t.hint); err != nil {
			return fmt.Errorf("the vendor did not confirm revoking the %s: %w", t.hint, err)
		}
	}
	return nil
}

// dropRenewal ends g's new sign-in that wasn't confirmed: its token is
// revoked at the vendor, then dropped, and the renewal forgotten (on g, which
// the caller saves). A token the vendor didn't confirm revoking is kept, with
// the renewal, so revoking can be tried again.
func (s *Server) dropRenewal(ctx context.Context, g *Grant) error {
	if g.Renewal == nil {
		return nil
	}
	tok, err := s.openRenewal(ctx, g)
	switch {
	case errors.Is(err, errNotFound):
	case err != nil:
		return fmt.Errorf("open the new sign-in's token to revoke it: %w", err)
	default:
		if err := s.revokeAt(ctx, g, g.Renewal.ClientID, tok); err != nil {
			return err
		}
		if _, _, err := s.KV.Delete(ctx, tenantPK(g.Tenant), skRenewal(g.ID)); err != nil {
			return fmt.Errorf("drop the new sign-in's revoked token: %w", err)
		}
	}
	g.Renewal = nil
	return nil
}

var errNoToken = errors.New("planque holds no token for this grant")

// accessToken returns a usable access token for g and the version of
// the record it came from. stale, when not 0, is a version the vendor
// refused: the token is refreshed unless someone already replaced it.
func (s *Server) accessToken(ctx context.Context, g *Grant, stale int64) (string, int64, error) {
	if moneyAccountOf(g) != "" {
		return "", 0, errMoneyAccount
	}
	if !g.live() { // its sign-in may be kept for another connection, or wait to be given back: it's no longer g's to use
		return "", 0, errNoToken
	}
	if g.Request.Connector != nil {
		return "", 0, s.checkConnector(ctx, g)
	}
	if g.signedOut() {
		return "", 0, signedOutErr(g)
	}
	if g.Request.NoSignIn {
		return "", 0, nil // nothing of ours goes with its calls: it asks no sign-in
	}
	tok, it, err := s.openToken(ctx, g)
	if errors.Is(err, errNotFound) && g.TokenOf != "" {
		return "", 0, s.signOut(ctx, g, "the connection whose sign-in it used was disconnected", CauseSharedSignInGone)
	}
	if errors.Is(err, errNotFound) {
		return "", 0, errNoToken
	}
	if err != nil {
		return "", 0, err
	}
	fresh := tok.Expiry.IsZero() || s.now().Add(refreshEarly).Before(tok.Expiry)
	if (stale == 0 && fresh) || (stale != 0 && it.Ver != stale) {
		return tok.Access, it.Ver, nil
	}
	return s.refresh(ctx, g, it.Ver)
}

// refresh replaces the token at version ver, once. In this process one
// call refreshes per grant; across processes the record's lease decides,
// and the others wait for the version after ver. A refresh token the
// vendor rotates is kept; one it does not send again stays.
func (s *Server) refresh(ctx context.Context, g *Grant, ver int64) (string, int64, error) {
	mu, _ := s.refreshing.LoadOrStore(g.ID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()

	tok, it, err := s.openToken(ctx, g)
	if err != nil {
		return "", 0, err
	}
	if it.Ver != ver {
		return tok.Access, it.Ver, nil // refreshed while we waited
	}
	now := s.now()
	leased := it
	leased.Lease = now.Add(refreshLease).UnixMilli()
	err = s.KV.Put(ctx, leased, store.Cond{Ver: &ver, LeaseFreeAt: now.UnixMilli()})
	if errors.Is(err, store.ErrCondition) {
		return s.waitRefresh(ctx, g, ver)
	}
	if err != nil {
		return "", 0, err
	}
	if tok.Refresh == "" {
		s.releaseLease(ctx, it, ver)
		return "", 0, s.signOut(ctx, g, "its token expired and the vendor gave no refresh token", CauseNoRefreshToken)
	}
	next, err := s.refreshToken(ctx, g, tok.Refresh)
	if err != nil {
		s.releaseLease(ctx, it, ver)
		if errors.Is(err, oauth.ErrInvalidGrant) {
			// What the vendor said of it tells an end by time from one by another sign-in; its words stand in the log, cut
			// to plain words, and never in the grant.
			var refused *oauth.GrantRefused
			if errors.As(err, &refused) {
				s.log().WarnContext(ctx, "refresh refused", slog.String("grant", g.ID), slog.String("uses", g.TokenOf),
					slog.String("server", hostOf(cmp.Or(g.Vendor.Issuer, g.Request.Server))), slog.String("why", refused.Why))
			}
			return "", 0, s.signOut(ctx, g, "the vendor refused its refresh (invalid_grant)", CauseRefreshRefused)
		}
		if errors.Is(err, oauth.ErrInvalidClient) {
			s.forgetClient(ctx, g)
			return "", 0, s.signOut(ctx, g, "the vendor no longer knows planque's client (invalid_client); the next sign-in registers again", CauseClientForgotten)
		}
		return "", 0, err
	}
	if next.Refresh == "" {
		next.Refresh = tok.Refresh
	}
	if next.Account == "" {
		next.Account = tok.Account
	}
	if tok.Account != "" && next.Account != tok.Account {
		s.releaseLease(ctx, it, ver)
		return "", 0, errors.New("the refreshed token is for another vendor account")
	}
	// A refresh answer that names no scope keeps the one granted before
	// (RFC 6749 §6), so what the token holds stays known.
	if next.Scope == "" {
		next.Scope = tok.Scope
	}
	if err := s.storeToken(ctx, g, next, &ver); err != nil {
		return "", 0, err
	}
	return next.Access, ver + 1, nil
}

// releaseLease clears the lease so another call may try the refresh.
func (s *Server) releaseLease(ctx context.Context, it store.Item, ver int64) {
	it.Lease = 0
	_ = s.KV.Put(ctx, it, store.Cond{Ver: &ver})
}

func (s *Server) waitRefresh(ctx context.Context, g *Grant, ver int64) (string, int64, error) {
	wait := s.RefreshWait
	if wait <= 0 {
		wait = refreshLease
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return "", 0, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		tok, it, err := s.openToken(ctx, g)
		if err != nil {
			return "", 0, err
		}
		if it.Ver != ver {
			return tok.Access, it.Ver, nil
		}
	}
	return "", 0, errors.New("another refresh of the vendor token did not finish in time")
}

// signedOut says the vendor ended g's sign-in: it waits for the owner to
// sign in again, or did and that sign-in isn't confirmed yet.
func (g *Grant) signedOut() bool {
	return g.Status == StatusNeedsReconnect || g.Reconnect
}

// signedOutErr is what a call through a signed-out grant answers: the
// taf says it can't be done now, and the owner reads why in tafs.
func signedOutErr(g *Grant) error {
	return signedOutError{vendorName(g)}
}

// signedOutError is the vendor ending the sign-in planque holds, told
// apart from other failures so a check that needed the vendor says so.
type signedOutError struct{ vendor string }

func (e signedOutError) Error() string {
	return fmt.Sprintf("%s ended the sign-in planque holds; the owner signs in to %s again in tafs", e.vendor, e.vendor)
}

// The causes planque keeps for a sign-out (SignedOutCause), the codes it also
// tells KIFF. An app words each from the cause, never as "expired" unless the
// sign-in really ran out.
const (
	// CauseRefreshRefused: the vendor stopped taking the sign-in (a refused
	// refresh, or a 401 on a call). Revoked by us, the vendor or the owner at
	// the vendor all look alike here.
	CauseRefreshRefused = "refresh_refused"
	// CauseSharedSignInGone: the connection used another connection's sign-in,
	// and that one was removed.
	CauseSharedSignInGone = "reused_sign_in_gone"
	// CauseNoRefreshToken: the access ran out and the vendor gave no way to
	// renew it: a real expiry.
	CauseNoRefreshToken = "no_refresh_token"
	// CauseClientForgotten: the vendor no longer knows the client planque
	// signed in with (invalid_client); planque dropped its cached
	// registration, so connecting again registers a new one.
	CauseClientForgotten = "client_forgotten"
)

// signedOutCauseOf is g's cause for the view: only while it's signed out.
func signedOutCauseOf(g *Grant) string {
	if g.statusListed() != StatusNeedsReconnect {
		return ""
	}
	return g.SignedOutCause
}

// vendorEndedIt: the vendor stopped taking the sign-in, which is what
// "Signed out by {vendor}" says. A shared sign-in's removal, a cause planque
// doesn't know and a grant signed out before the cause was kept read plain.
func vendorEndedIt(g *Grant) bool {
	return g.SignedOutCause == CauseRefreshRefused || g.SignedOutCause == CauseNoRefreshToken || g.SignedOutCause == CauseClientForgotten
}

// signOut marks a connected grant as signed out by its vendor, so its
// calls are refused saying why and the owner's next sign-in really signs
// in, rather than finding the grant connected. It reads the grant again,
// so a sign-in someone else just confirmed isn't undone.
//
// The change to signed out, and only it, is told to KIFF, so the people who
// see the taf hear of it (connection_signed_out): reason is planque's code
// for why. It's marked to tell before the grant is saved, so a notice KIFF
// didn't take is sent again by the sweep.
func (s *Server) signOut(ctx context.Context, g *Grant, why, reason string) error {
	now, err := s.loadGrant(ctx, g.Tenant, g.ID)
	if err == nil && now.Status == StatusPending && now.Connected != nil {
		// Tools added to it wait for the owner: they go, and it's signed out
		// with what it had, so the owner reads that a sign-in is needed
		// before any tap, never a sign-in after "no second sign-in".
		if derr := s.dropAddition(ctx, now, "the added tools waiting for approval were dropped: its sign-in couldn't be used"); derr != nil {
			s.log().WarnContext(ctx, "the addition wasn't dropped before signing out", slog.String("grant", g.ID), logerr.Err(derr))
		}
	}
	if err == nil && now.Status == StatusConnected {
		// A reused sign-in that's gone isn't this grant's any more: it signs
		// in (or takes a key) on its own (kiff/planque#36).
		now.Status, now.Reason, now.TokenOf = StatusNeedsReconnect, why, ""
		now.SignedOutAt = s.now().UTC().Truncate(time.Second)
		now.SignedOutCause = reason
		now.event(s.now(), "signed out by "+vendorName(now)+": "+why+"; waiting for the owner to sign in again")
		if err = s.markTell(ctx, now, reason); err == nil {
			if err = s.saveGrant(ctx, now); err == nil {
				*g = *now
				s.tellSignedOut(ctx, now, reason)
			}
		}
	}
	if err != nil && !errors.Is(err, store.ErrCondition) {
		s.log().WarnContext(ctx, "signed-out grant not marked", slog.String("grant", g.ID), logerr.Err(err))
	}
	s.log().InfoContext(ctx, "grant signed out by its vendor", slog.String("grant", g.ID), slog.String("why", why))
	return signedOutErr(g)
}

// scopeNames are a token answer's scope names, space-separated as OAuth
// writes them, once each; nil for none.
func scopeNames(scope string) []string {
	var names []string
	for _, name := range strings.Fields(scope) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// revokeTokenPair revokes a token answer's refresh and access tokens where
// the vendor offers revocation, best effort: the token is never kept either
// way.
func (s *Server) revokeTokenPair(ctx context.Context, g *Grant, tok oauth.Token) {
	for _, t := range []struct{ tok, hint string }{{tok.Refresh, "refresh_token"}, {tok.Access, "access_token"}} {
		if t.tok != "" {
			_ = s.revokeToken(ctx, g, t.tok, t.hint)
		}
	}
}
