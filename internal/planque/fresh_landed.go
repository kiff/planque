package planque

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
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
	// Mode is its mode as read at confirm, "live" or "test"; empty where it couldn't be read, never taken as test.
	Mode string `json:"mode,omitempty"`
	// Name is the account's name, for its person to read on the yes: never logged.
	Name string `json:"name,omitempty"`
	// List is what the yes moves, this connection first.
	List []freshMove `json:"list"`
	// Until is when the hold runs out.
	Until time.Time `json:"until"`
}

// landedMode is a mode as the yes names it: one that couldn't be read is a value of its own, never left out.
func landedMode(mode string) string {
	if mode == "" {
		return "unread"
	}
	return mode
}

// landedSHA256 is the hash a yes over the account a fresh sign-in landed on names: sha256, lowercase hex, of the JCS bytes
// of {"account": the vendor's id, "list": the list's hash (freshMovesSHA256), "mode": its mode (landedMode)}. Every phone
// works it out from what it drew (testdata/fresh-landed.json).
func landedSHA256(account, mode string, list []freshMove) string {
	b, err := json.Marshal(map[string]string{"account": account, "list": freshMovesSHA256(list), "mode": landedMode(mode)})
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

// landedView is the account a held fresh sign-in landed on, as its person's own session reads it on the grant.
type landedView struct {
	AccountName   string    `json:"account_name,omitempty"`
	VendorAccount string    `json:"vendor_account,omitempty"`
	Mode          string    `json:"mode"`
	LandedSHA256  string    `json:"landed_sha256"`
	Until         time.Time `json:"until"`
}

func (l *freshLanded) view() *landedView {
	return &landedView{AccountName: l.Name, VendorAccount: l.VendorAccount, Mode: landedMode(l.Mode), LandedSHA256: landedSHA256(l.VendorAccount, l.Mode, l.List), Until: l.Until}
}

// onList keeps of moves those the list names, in moves' order.
func onList(moves, list []freshMove) []freshMove {
	return slices.DeleteFunc(slices.Clone(moves), func(m freshMove) bool {
		return !slices.ContainsFunc(list, func(l freshMove) bool { return l.ID == m.ID })
	})
}

// holdFresh holds a fresh sign-in at its confirm: the account it landed on is kept with the list its first yes named, and
// nothing moves. One whose app's read gave no id of the vendor's for the account can't be bound by a yes, since a name
// can be two accounts', so it moves nothing at all: its person connects the app again plainly.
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
	g.FreshLanded = &freshLanded{VendorAccount: g.Connector.VendorAccount, Mode: g.Connector.Mode, Name: g.Connector.AccountName, List: moves, Until: s.now().Add(freshLandedWait)}
	// The hold ends as a sign-in not confirmed in time does: by then the sweep ends the new sign-in (endNewSignIn), and
	// the connection waits signed out as it was. No code goes with it, so no confirm can take it up again.
	g.ConfirmBy = g.FreshLanded.Until
	g.event(s.now(), "signed in on a fresh sign-in: held for its person's yes over the account it landed on")
	if err := s.saveGrant(ctx, g); err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(r, g)
	v.FreshLanded = g.FreshLanded.view()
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
	case g.FreshLanded == nil:
		writeCoded(w, http.StatusConflict, CodeFreshLandedNone, "no sign-in of this connection waits for a yes over its account")
		return
	case g.isSomebodyElses(sr.approval.Subject):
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
	moves, err := s.freshMovesRead(r.Context(), g)
	if err != nil {
		writeCoded(w, http.StatusServiceUnavailable, CodeFreshListUnsigned, "the connections this yes would bring back couldn't be read: nothing was moved; try again")
		return
	}
	moves = onList(moves, g.FreshLanded.List)
	if req.LandedSHA256 == "" || landedSHA256(g.FreshLanded.VendorAccount, g.FreshLanded.Mode, moves) != req.LandedSHA256 {
		writeCoded(w, http.StatusConflict, CodeFreshLandedChanged, "the account, its mode or the connections this yes names aren't the ones it landed on now: nothing was moved")
		return
	}
	g.FreshList = make([]string, len(moves))
	for i, m := range moves {
		g.FreshList[i] = m.ID
	}
	g.FreshLanded, g.ConfirmBy = nil, time.Time{}
	ids, err := s.freshConnector(r, g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(r, g)
	v.Grants = ids
	writeJSON(w, http.StatusOK, v)
}
