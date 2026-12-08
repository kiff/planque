package planque

import (
	"encoding/json"
	"net/http"
	"slices"
)

// exportMine is one person's own part of the oversight record: the
// connections and triggers their own devices approved, each with the
// approval and what is needed to check it, and nothing else of the
// account (not which tafs use a connection, nor what shares its sign-in). Anyone who may answer a hold may ask it, for themself only; the
// whole account's record stays export's, for those who may export the
// account. planque keeps no devices and no person per Chrome, so a
// person's own part here is what they signed.
//
// Whose an approval is comes from KIFF when it was made (Approval.Subject),
// and whose this request is from KIFF now: an approval kept without one,
// from before KIFF said, is no one's here, and stays in the account's.
func (s *Server) exportMine(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	who := sr.approval.Subject
	if who == "" {
		writeErr(w, http.StatusForbidden, "KIFF didn't say whose device signed this, so there is nothing of yours to give")
		return
	}
	items, err := s.KV.Query(r.Context(), tenantPK(sr.tenant), "GRANT#")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	mine := map[string]bool{}
	for _, it := range items {
		var g Grant
		if json.Unmarshal(it.Doc, &g) == nil && g.Approval != nil && g.Approval.Subject == who {
			mine[g.ID] = true
		}
	}
	gs, err := s.grants(r, sr.tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	gs = slices.DeleteFunc(gs, func(g grantView) bool { return !mine[g.ID] })
	// Which tafs use a connection, and which others share its sign-in, are
	// the account's, not what the person signed: the account's list and its
	// export carry them.
	for i := range gs {
		gs[i].UsedBy, gs[i].SharesSignIn = nil, nil
	}
	triggers, err := s.accountTriggers(r.Context(), sr.tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	triggers = slices.DeleteFunc(triggers, func(t triggerRecord) bool { return t.Approval.Subject != who })
	w.Header().Set("Content-Disposition", `attachment; filename="planque-mine-`+s.now().UTC().Format("2006-01-02")+`.json"`)
	writeJSON(w, http.StatusOK, map[string]any{
		"format":                "planque.oversight.mine.v1",
		"tenant":                sr.tenant,
		"exported_at":           s.now().UTC(),
		"how_to_verify":         howToVerify,
		"grants":                gs,
		"triggers":              triggers,
		"trigger_how_to_verify": triggerHowToVerify,
	})
}
