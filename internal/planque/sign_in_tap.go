package planque

import (
	"errors"
	"net/http"
	"slices"

	"github.com/kiff/planque/internal/appconfig"
	"github.com/kiff/planque/internal/kiff"
)

// Signing in to an app before anything is approved. A person's own tap opens the app's page, from their own session and with
// no signature: whoever signs in proves it there, and planque holds the sign-in unused. It connects no tool, a taf can call
// nothing with it, and one that no approval names is revoked at its deadline (holdTTL). What connects it is the person's
// signature on the taf's draft (job_yes.go), or on its tools as before. A fingerprint is asked for a yes to something the
// person can read, and here there's nothing yet to say yes to.

// CodeNeedsSignature is the refusal of a tap where the sign-in would give something by itself, or bring back something
// approved before: the app asks for the signature instead, on the route that takes it.
const CodeNeedsSignature = "signature_required"

var errNeedsSignature = apiCoded{apiError{http.StatusConflict, "this one is approved with a signature: a tap opens only a sign-in that gives nothing yet"}, CodeNeedsSignature, ""}

// opensByATap says signing in to g gives nothing by itself: a first sign-in at the app's own page, with no tool asked for and
// no read of Setup's, on a grant that holds no sign-in and never connected.
func (g *Grant) opensByATap() bool {
	switch g.Status {
	case StatusPending, StatusApproved, StatusSignedIn:
	default:
		return false
	}
	// A managed app, or a vendor's own server. A key, a browser, and a kind added one day are approved with a signature.
	c := g.Request.Connector
	switch {
	case c != nil:
	case g.Request.API != nil || g.Request.Browser != nil || g.Request.Kind != "" && g.Request.Kind != appconfig.MCP:
		return false
	}
	return len(g.Request.Tools) == 0 && (c == nil || len(c.Tools) == 0) && len(g.Request.SetupReads) == 0 && len(g.Request.Profile) == 0 &&
		g.Connected == nil && len(g.Tools) == 0 && !g.SignedIn && !g.Reconnect
}

// openedByATap says a person opened g's sign-in page with a tap and didn't finish: nobody approved anything, and planque holds
// no sign-in. To every reader it's a request that still waits (statusSaid).
func (g *Grant) openedByATap() bool {
	return g.Status == StatusApproved && g.Approval != nil && g.Approval.Tap && !g.SignedIn && g.Connected == nil
}

// saysNo says me is a person who may connect this account's tools, in their own session: whoever may say yes to a request may
// end it, with no signature and from any device, since a no only takes away. Never an API key, nor a key or session bound to
// an agent.
func saysNo(me kiff.Me) bool {
	return !me.APIKey && me.AgentID == "" && slices.Contains(me.Capabilities, capConnect)
}

// tapsOnTheirDevice says me is a person who may connect tools, in their own session on a device KIFF names: never an API
// key, nor a key or session bound to an agent. The device is what the sign-in is finished from.
func tapsOnTheirDevice(me kiff.Me) bool {
	return saysNo(me) && me.DeviceID != ""
}

// goesOnElsewhere says a is the same person's as the tap that opened g's sign-in, from another device of theirs. The rule
// that only the approving device finishes a sign-in protects a signature. A tap gave nothing, so whoever began on their
// computer and goes on with their phone starts it again there, and what the first left unfinished is revoked.
func (g *Grant) goesOnElsewhere(a Approval) bool {
	return g.Approval != nil && g.Approval.Tap && g.Approval.Subject != "" && g.Approval.Subject == a.Subject && !g.Approval.SameSigner(a)
}

// tapped admits a person's own session where signed asks for a signature, for the two steps of a sign-in that gives nothing
// yet. next checks the grant (opensByATap).
func (s *Server) tapped(next func(http.ResponseWriter, *http.Request, signedRequest)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenant := r.PathValue("tenant")
		body, err := readBody(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		me, err := s.agentKey(r, tenant)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !tapsOnTheirDevice(me) {
			writeErr(w, http.StatusForbidden, "only a person who connects this account's tools opens a sign-in, in their own session on their device")
			return
		}
		// An account with no key of its own yet is no reason to stop: a tap gives nothing, so it makes none and needs none.
		var e Enrolment
		if _, err := getDoc(r.Context(), s.KV, tenantPK(tenant), skEnrolment, &e); err != nil && !errors.Is(err, errNotFound) {
			s.fail(w, r, err)
			return
		}
		if s.refuseHalted(w, r, tenant) {
			return
		}
		next(w, r, signedRequest{tenant: tenant, body: body, enrolment: e, approval: Approval{Tap: true, DeviceID: me.DeviceID,
			Subject: me.Subject, Platform: me.DevicePlatform, Fingerprint: me.DeviceID, Body: string(body), ApprovedAt: s.now().UTC()}})
	}
}
