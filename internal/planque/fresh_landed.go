package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/jcs"
	"github.com/kiff/planque/internal/words"
)

// freshLandedWait is how long a fresh sign-in held for its person's yes over the account it landed on waits for that
// yes, as an ask does: past it, the yes moves nothing, and the person signs in again.
const freshLandedWait = 15 * time.Minute

// Codes for a yes over the account a fresh sign-in landed on that moves nothing.
const (
	CodeFreshLandedNone    = "fresh_landed_none"    // no sign-in of this connection waits for that yes
	CodeFreshLandedExpired = "fresh_landed_expired" // the hold ran out: the person signs in again
	CodeFreshLandedChanged = "fresh_landed_changed" // the account, its mode or the list isn't the one the yes names
	CodeFreshLandedUnnamed = "fresh_landed_unnamed" // the account it landed on can't be named: the person connects plainly
)

// freshLanded is a fresh sign-in held after the vendor's page (Server.FreshLanded): its connection and every other on its
// list stay signed out until their person's own yes over the account it landed on, which binds the vendor's own id for that
// account and its mode, and the list. A connection keeps no account it had, so none moves onto any account unasked.
type freshLanded struct {
	// VendorAccount is the vendor's own id for the account the sign-in landed on (ConnectorState.VendorAccount).
	VendorAccount string `json:"vendor_account,omitempty"`
	// Mode is its mode as the yes names it (landedMode): "live" or "test" as read at confirm, "unread" where an app with
	// modes didn't say, never taken as test, and "none" for an app without modes.
	Mode string `json:"mode,omitempty"`
	// Name is the account's name, for its person to read on the yes: never logged.
	Name string `json:"name,omitempty"`
	// List is what the yes moves, this connection first.
	List []freshMove `json:"list"`
	// Until is when the hold runs out.
	Until time.Time `json:"until"`
}

// landedMode is a mode as the yes names it: for an app with modes, one that couldn't be read is a value of its own, never
// left out and never test; an app without modes has "none".
func landedMode(mode string, modes bool) string {
	switch {
	case !modes:
		return "none"
	case mode == "":
		return "unread"
	}
	return mode
}

// landedSHA256 is the hash a yes over the account a fresh sign-in landed on names: sha256, lowercase hex, of the JCS bytes
// of {"account": the vendor's id or login (VendorAccount), "list": the list's hash (freshMovesSHA256), "mode": its mode as
// the yes names it (landedMode)}. Every phone works it out from what it drew (testdata/fresh-landed.json).
func landedSHA256(account, mode string, list []freshMove) string {
	b, err := json.Marshal(map[string]string{"account": account, "list": freshMovesSHA256(list), "mode": mode})
	if err != nil {
		return ""
	}
	c, err := jcs.Canonical(b)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(c)
	return hex.EncodeToString(sum[:])
}

// landedView is the account a held fresh sign-in landed on, as its person's own session reads it on the grant, with the
// list its yes moves as it stands now and the hash over them. A list that can't be read now is served with no hash: the
// yes can't be given over it, and the app says try again.
type landedView struct {
	AccountName   string      `json:"account_name,omitempty"`
	VendorAccount string      `json:"vendor_account,omitempty"`
	Mode          string      `json:"mode"`
	List          []freshMove `json:"list"`
	LandedSHA256  string      `json:"landed_sha256,omitempty"`
	Until         time.Time   `json:"until"`
}

// landedNow is what a held fresh sign-in's yes moves as it stands now: the connections that still move (freshMovesRead),
// of those its hold was given for. The view and the yes both go by it, so what's served is what's checked.
func (s *Server) landedNow(ctx context.Context, g *Grant) ([]freshMove, error) {
	moves, err := s.freshMovesRead(ctx, g)
	if err != nil {
		return nil, err
	}
	return onList(moves, g.FreshLanded.List), nil
}

func (s *Server) landedView(ctx context.Context, g *Grant) *landedView {
	l := g.FreshLanded
	v := &landedView{AccountName: l.Name, VendorAccount: l.VendorAccount, Mode: l.Mode, List: l.List, Until: l.Until}
	if moves, err := s.landedNow(ctx, g); err == nil {
		v.List, v.LandedSHA256 = moves, landedSHA256(l.VendorAccount, l.Mode, moves)
	}
	return v
}

// onList keeps of moves those the list names, in moves' order.
func onList(moves, list []freshMove) []freshMove {
	return slices.DeleteFunc(slices.Clone(moves), func(m freshMove) bool {
		return !slices.ContainsFunc(list, func(l freshMove) bool { return l.ID == m.ID })
	})
}

// holdFresh holds a fresh sign-in at its confirm: the account it landed on is kept with the list its first yes named, and
// nothing moves. One whose app's read gave neither the vendor's id for the account nor its login can't be bound by a yes,
// since a display name can be two accounts', so it moves nothing at all: its person connects the app again plainly.
func (s *Server) holdFresh(w http.ResponseWriter, r *http.Request, g *Grant) {
	ctx := r.Context()
	moves, err := s.freshMovesRead(ctx, g)
	if err != nil {
		writeCoded(w, http.StatusServiceUnavailable, CodeFreshListUnsigned, "the connections this sign-in would bring back couldn't be read: nothing was moved; sign in again")
		return
	}
	if len(g.FreshList) > 0 {
		moves = onList(moves, freshMovesOf(g.FreshList))
	}
	if g.Connector == nil || g.Connector.VendorAccount == "" {
		// The new sign-in goes at once, and the connection waits signed out as it was.
		if err := s.endNewSignIn(ctx, g, "a fresh sign-in whose account can't be named: nothing moved; connect the app again"); err != nil {
			s.fail(w, r, err)
			return
		}
		writeCoded(w, http.StatusConflict, CodeFreshLandedUnnamed, "the account this sign-in landed on can't be named, so nothing was moved: connect the app again")
		return
	}
	g.FreshLanded = &freshLanded{VendorAccount: g.Connector.VendorAccount, Mode: landedMode(g.Connector.Mode, hasModes(g.Request.Connector.Toolkit)),
		Name: g.Connector.AccountName, List: moves, Until: s.now().Add(freshLandedWait)}
	// The hold ends as a sign-in not confirmed in time does: by then the sweep ends the new sign-in (endNewSignIn), and
	// the connection waits signed out as it was. No code goes with it, so no confirm can take it up again.
	g.ConfirmBy = g.FreshLanded.Until
	g.event(s.now(), "signed in on a fresh sign-in: held for its person's yes over the account it landed on")
	if err := s.saveGrant(ctx, g); err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(r, g)
	v.FreshLanded = s.landedView(ctx, g)
	writeJSON(w, http.StatusOK, v)
}

// freshMovesOf are a list's entries by id alone, for matching.
func freshMovesOf(ids []string) []freshMove {
	out := make([]freshMove, len(ids))
	for i, id := range ids {
		out[i] = freshMove{ID: id}
	}
	return out
}

// connectLanded is the person's yes over the account a held fresh sign-in landed on: signed with the phone's approval key,
// over the grant's digest and the landed hash. It moves the list only where the hold stands and is the person's, and the
// account, its mode and the list worked out now are the ones the yes names.
func (s *Server) connectLanded(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	var req struct {
		Digest       string          `json:"digest"`
		Profile      *ProfileDigests `json:"kiff_profile,omitempty"`
		LandedSHA256 string          `json:"landed_sha256"`
	}
	if err := decodeStrict(sr.body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	lang, _ := speech(r, g)
	switch {
	case g.FreshLanded == nil || g.Status != StatusSignedIn || !g.Reconnect:
		// Only a sign-in held as it was: one ended, disconnected or signed out since moves nothing.
		writeCoded(w, http.StatusConflict, CodeFreshLandedNone, "no sign-in of this connection waits for a yes over its account")
		return
	case sr.approval.Subject == "" || sr.approval.Subject != g.signedInBy():
		// Only the person whose connection it is moves it, as with its first yes.
		writeWorded(w, http.StatusForbidden, CodeNotTheirSignIn, errNotTheirSignIn.Error(), words.NotYourSignInIn(lang))
		return
	}
	if _, _, ok := g.signed(req.Digest); !ok {
		writeWorded(w, http.StatusConflict, CodeApprovalNotThis, "the signed digest is not this grant's: nothing was moved", words.ApproveRefused(askedLang(r, g)).NotThis)
		return
	}
	if err := profileApproval(g.Request.Profile, req.Profile); err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.now().Before(g.FreshLanded.Until) {
		// Ended now as the sweep would end it: the new sign-in goes, and the connection waits signed out.
		if _, err := s.expire(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
		writeCoded(w, http.StatusGone, CodeFreshLandedExpired, "the yes came after its sign-in stopped waiting: nothing was moved; sign in again")
		return
	}
	moves, err := s.landedNow(r.Context(), g)
	if err != nil {
		writeCoded(w, http.StatusServiceUnavailable, CodeFreshListUnsigned, "the connections this yes would bring back couldn't be read: nothing was moved; try again")
		return
	}
	if req.LandedSHA256 == "" || landedSHA256(g.FreshLanded.VendorAccount, g.FreshLanded.Mode, moves) != req.LandedSHA256 {
		writeCoded(w, http.StatusConflict, CodeFreshLandedChanged, "the account, its mode or the connections this yes names aren't the ones it landed on now: nothing was moved")
		return
	}
	g.FreshLanded, g.ConfirmBy = nil, time.Time{}
	if g.FreshFrom == "" {
		// A sign-in again, held since its account couldn't be shown to be the one it had: this connection alone.
		if err := s.signedInAgainOn(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	g.FreshList = make([]string, len(moves))
	for i, m := range moves {
		g.FreshList[i] = m.ID
	}
	ids, err := s.freshConnector(r, g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(r, g)
	v.Grants = ids
	writeJSON(w, http.StatusOK, v)
}

// How a sign-in again is bound to the account its connection had (sameAccountBy).
const (
	accountGo    = "go"    // shown to be that account
	accountOther = "other" // shown to be another
	accountAsk   = "ask"   // can't be shown either way: held for its person's yes over the account it landed on
	accountNone  = "none"  // the account it landed on can't be told apart at all: nothing moves, and no yes is asked
	// accountByName: the app's read gives no id or login, so only its name is known. It goes as before while phones don't
	// draw the yes (Server.FreshLanded off); once they do it moves nothing, as a fresh sign-in whose account can't be named
	// (holdFresh): no yes can bind to a name two accounts can share.
	accountByName = "name"
)

// errHeldForYes: a sign-in again held for its person's yes (holdSame); nothing failed, and the grant says so.
var errHeldForYes = errors.New("held for its person's yes over the account it landed on")

// sameAccountBy says how a sign-in again whose name matches is bound to the account its connection had, whether the
// switch is on or off. An app outside planque's who-am-I table, or whose read gives no id or login, is told by its name
// alone (accountByName): as before with the switch off, and with it on not reconnected, so its person connects it again. A new account its read gives no id or login for moves nothing at all. Otherwise the id or login decides, and for an app with modes the mode too, never a name alone: one kept
// differs, another account; one not kept yet (a connection from before it was read), or a mode moved or not read, asks.
func sameAccountBy(g *Grant) string {
	entry, ok := whoAmI[strings.ToLower(g.Request.Connector.Toolkit)]
	if !ok || entry.ID == "" {
		return accountByName
	}
	now := g.Connector.VendorAccount
	var kept, keptMode string
	if was := g.signedOutOf(); was != nil {
		kept, keptMode = was.VendorAccount, was.Mode
	}
	switch {
	case now == "":
		// No yes can be bound to an account its read didn't tell apart, as with a fresh sign-in (holdFresh).
		return accountNone
	case kept != "" && !strings.EqualFold(kept, now):
		return accountOther
	case hasModes(g.Request.Connector.Toolkit):
		if kept == "" || keptMode == "" || keptMode != g.Connector.Mode {
			return accountAsk
		}
		return accountGo
	case kept != "":
		return accountGo
	case strings.EqualFold(g.ReconnectName, now):
		// Kept before its login was read, under a name that is that very login.
		return accountGo
	}
	return accountAsk
}

// holdSame holds a sign-in again that can't be shown to be on its connection's account for its person's yes over the
// one it landed on, as a fresh one is: nothing is connected until then, and the hold ends as a sign-in not confirmed in
// time does.
func (s *Server) holdSame(ctx context.Context, g *Grant) error {
	g.FreshLanded = &freshLanded{VendorAccount: g.Connector.VendorAccount, Mode: landedMode(g.Connector.Mode, hasModes(g.Request.Connector.Toolkit)),
		Name: g.Connector.AccountName, List: []freshMove{{ID: g.ID, Taf: label(g.Request.AgentName)}}, Until: s.now().Add(freshLandedWait)}
	g.ConfirmBy = g.FreshLanded.Until
	g.event(s.now(), "signed in again: held for its person's yes over the account it landed on")
	if err := s.saveGrant(ctx, g); err != nil {
		return err
	}
	return errHeldForYes
}
