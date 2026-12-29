package planque

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// An account deleted from KIFF's dashboard, not the app (the app's deletion
// is the phone's signed intent, deletions.go). KIFF's server calls three
// steps, each with KIFF's signed step for that one step on that one account
// (permit.VerifyDeletionStep), and planque reads the account's state back
// from KIFF with it before acting:
//
//   - halt, at the dashboard delete: every connection's vendor sign-in is
//     revoked at once and dropped here, and the connection waits for a new
//     sign-in. Nothing is erased, and no connection is made or signed in to
//     while the halt stands.
//   - resume, on a restore inside the grace window: the halt is lifted. The
//     connections are all there, each needing a sign-in again.
//   - erase, once the window has ended and KIFF has the account erasing: the
//     same erase as the app's (eraseAll). Asked again from part-way it goes
//     on, and once done it answers 204.
//
// A state that can't be read, or doesn't match the step, does nothing: KIFF's
// daily sweep asks again.

// CauseAccountDeleted: the account was deleted from KIFF's dashboard, so
// planque revoked the sign-in at once; restored inside the grace window, the
// owner signs in again.
const CauseAccountDeleted = "account_deleted"

// skDeletionHalt keeps a dashboard deletion's halt under the account, so the
// account's erase takes it with everything else.
const skDeletionHalt = "KIFF_DELETION_HALT"

type deletionHalt struct {
	At string `json:"at"`
	By string `json:"by"` // KIFF's step id
}

// deletionAudience is the receiver KIFF names in a step for planque, as
// KIFF posts to it (<receiver>/<step>): planque's own public address with
// the account in it, never the Host a caller sends.
func (s *Server) deletionAudience(tenant string) string {
	return s.BaseURL + "/v1/accounts/" + tenant + "/kiff-deletion"
}

// haltedForDeletion says g was signed out by a dashboard deletion's halt and
// holds no sign-in since.
func haltedForDeletion(g *Grant) bool {
	return g.Status == StatusNeedsReconnect && g.SignedOutCause == CauseAccountDeleted
}

// deletionHalted says a dashboard deletion's halt stands on tenant. A
// record that can't be read is an error, never a halt lifted.
func (s *Server) deletionHalted(ctx context.Context, tenant string) (bool, error) {
	var h deletionHalt
	if _, err := getDoc(ctx, s.KV, tenantPK(tenant), skDeletionHalt, &h); errors.Is(err, errNotFound) {
		return false, nil
	} else if err != nil {
		return true, err
	}
	return true, nil
}

// refuseHalted answers a request that would give authority on an account
// a dashboard deletion halted, and says it did.
func (s *Server) refuseHalted(w http.ResponseWriter, r *http.Request, tenant string) bool {
	halted, err := s.deletionHalted(r.Context(), tenant)
	if err != nil {
		s.fail(w, r, err)
		return true
	}
	if halted {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "this account was deleted, so nothing is connected on it", "code": "account_deleted"})
	}
	return halted
}

// stepAllowed says KIFF's state allows step now.
func stepAllowed(step string, d kiff.DeletionState, now time.Time) bool {
	if d.DeletedVia == "app" {
		return false
	}
	switch step {
	case permit.StepHalt:
		return d.State == "deleted_pending"
	case permit.StepResume:
		return d.State == "active"
	case permit.StepErase:
		return d.State == "erasing" && d.WindowEnds != nil && !d.WindowEnds.After(now)
	}
	return false
}

// kiffDeletion serves POST /v1/accounts/{tenant}/kiff-deletion/{step}.
func (s *Server) kiffDeletion(w http.ResponseWriter, r *http.Request) {
	tenant, step := r.PathValue("tenant"), r.PathValue("step")
	if step != permit.StepHalt && step != permit.StepResume && step != permit.StepErase {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if s.Permits == nil || s.KIFF == nil || s.BaseURL == "" {
		writeErr(w, http.StatusServiceUnavailable, "accounts can't be deleted here")
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, err := s.Permits.VerifyDeletionStep(r.Context(), token, permit.DeletionStep{Tenant: tenant, Step: step, Audience: s.deletionAudience(tenant)})
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": permit.ErrDeletionStep.Error(), "code": "bad_step"})
		return
	}
	state, err := s.KIFF.DeletionStateOf(r.Context(), tenant, token)
	if err != nil {
		s.log().WarnContext(r.Context(), "kiff deletion: state unread; nothing done", slog.String("tenant", tenant), slog.String("step", step), slog.String("signed", id), logerr.Err(err))
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "KIFF's state for the account couldn't be read; nothing was done", "code": "state_unread"})
		return
	}
	if !stepAllowed(step, state, s.now()) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "KIFF doesn't have the account in a state for " + step, "code": "state_mismatch"})
		return
	}
	s.log().InfoContext(r.Context(), "kiff deletion", slog.String("tenant", tenant), slog.String("step", step), slog.String("signed", id))
	switch step {
	case permit.StepHalt:
		s.haltForDeletion(w, r, tenant, token, id)
	case permit.StepResume:
		if _, _, err := s.KV.Delete(r.Context(), tenantPK(tenant), skDeletionHalt); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"step": step, "done": true})
	case permit.StepErase:
		// An account with no key of its own can still have a request waiting, and a sign-in that a tap began: they go too.
		var e Enrolment
		_, err := getDoc(r.Context(), s.KV, tenantPK(tenant), skEnrolment, &e)
		if err != nil && !errors.Is(err, errNotFound) {
			s.fail(w, r, err)
			return
		}
		had := err == nil
		grants, problems, err := s.eraseAll(r.Context(), tenant, e, "kiff:"+id)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the erase didn't finish; asking again goes on from there", "code": "erase_unfinished"})
			return
		}
		if !had && grants == 0 { // erased already, or never used
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"step": step, "done": true, "grants": grants, "problems": problems})
	}
}

// haltForDeletion keeps the halt, then revokes and drops every live
// connection's vendor sign-in, each left waiting for a new sign-in. A
// restore that lands meanwhile (KIFF has the account active again) lifts the
// halt; the sign-ins already revoked stay revoked.
func (s *Server) haltForDeletion(w http.ResponseWriter, r *http.Request, tenant, token, id string) {
	ctx := r.Context()
	h := deletionHalt{At: s.now().UTC().Format(time.RFC3339), By: id}
	if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(tenant), SK: skDeletionHalt}, h, store.Cond{}); err != nil {
		s.fail(w, r, err)
		return
	}
	grants, err := s.accountGrants(ctx, tenant)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the account's connections couldn't be read; asking again goes on from there", "code": "halt_unfinished"})
		return
	}
	// Every connection is marked first, then each sign-in is revoked: a
	// sign-in two connections share is kept while either still holds it
	// (signInUsers), and here neither does.
	// unfinished are what the halt couldn't do here: a connection not
	// marked, a card not canceled. Any one answers 503, so KIFF sends the
	// halt again, which skips what's done (haltedForDeletion).
	var unfinished []string
	var halted []*Grant
	ids := make([]string, len(grants))
	for i, g := range grants {
		ids[i] = g.ID
	}
	ctx = endingTogether(ctx, ids) // the account's every connection ends
	for _, listed := range grants {
		if !listed.live() || haltedForDeletion(listed) {
			continue
		}
		g, err := s.loadGrant(ctx, tenant, listed.ID)
		if err != nil {
			unfinished = append(unfinished, listed.ID+": "+err.Error())
			continue
		}
		held := *g
		g.Status, g.TokenOf, g.Reconnect, g.FreshFrom = StatusNeedsReconnect, "", false, ""
		g.Reason = "the account was deleted; restored, it needs a new sign-in"
		g.SignedOutAt = s.now().UTC().Truncate(time.Second)
		g.SignedOutCause = CauseAccountDeleted
		g.event(s.now(), "signed out: the account was deleted, and planque revoked the sign-in")
		if err := s.saveGrant(ctx, g); err != nil {
			unfinished = append(unfinished, g.ID+": "+err.Error())
			continue
		}
		halted = append(halted, &held)
	}
	// A vendor that didn't confirm a revocation keeps nothing planque can
	// use (the tokens are dropped here either way), but it's said, with
	// KIFF's step id.
	for _, g := range halted {
		var problems []string
		if g.Renewal != nil {
			if err := s.dropRenewal(ctx, g); err != nil {
				problems = append(problems, err.Error())
			}
		}
		problems = append(problems, s.revokeTokens(ctx, g)...)
		for _, p := range problems {
			s.log().WarnContext(ctx, "kiff deletion: a sign-in's revocation isn't confirmed", slog.String("tenant", tenant), slog.String("grant", g.ID), slog.String("signed", id), slog.String("problem", p))
		}
	}
	unfinished = append(unfinished, s.endCardsForDeletion(ctx, tenant)...)
	if len(unfinished) > 0 {
		for _, u := range unfinished {
			s.log().WarnContext(ctx, "kiff deletion: the halt didn't finish", slog.String("tenant", tenant), slog.String("signed", id), slog.String("left", u))
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the halt didn't finish; asking again goes on from there", "code": "halt_unfinished"})
		return
	}
	if after, err := s.KIFF.DeletionStateOf(ctx, tenant, token); err == nil && after.State == "active" {
		_, _, _ = s.KV.Delete(ctx, tenantPK(tenant), skDeletionHalt)
		writeJSON(w, http.StatusConflict, map[string]any{"error": "KIFF restored the account while it was being halted; its connections need a new sign-in", "code": "restored"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"step": permit.StepHalt, "done": true, "signed_out": len(halted)})
}

// endCardsForDeletion cancels every purchase card planque made for tenant
// that's still active, whatever its case, and says which it couldn't.
func (s *Server) endCardsForDeletion(ctx context.Context, tenant string) []string {
	items, err := s.KV.Query(ctx, pkIssuing, "CASECARD#"+tenant+"#")
	if err != nil {
		return []string{"the account's cards couldn't be read: " + err.Error()}
	}
	var left []string
	for _, it := range items {
		var card issuedCard
		if json.Unmarshal(it.Doc, &card) != nil || card.Tenant != tenant {
			left = append(left, it.SK+": unreadable")
			continue
		}
		if !card.EndedAt.IsZero() {
			continue
		}
		if !s.endCaseCard(ctx, tenant, card.Case, card.Version, cardEndedAccountDeleted) {
			left = append(left, "card "+card.Card+" not canceled")
		}
	}
	return left
}
