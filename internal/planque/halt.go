package planque

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/permit"
)

// The owner's halt: before planque sends anything to a
// vendor for an agent (a relay call, a Setup read), it asks KIFF, with the
// account's connector key, whether the agent or its account is halted. It
// refuses while either is, and refuses a permit issued at or before the
// latest halt even once resumed, whatever the permit's lifetime. When KIFF
// can't say, it refuses: a halt is never assumed lifted.

// haltRefusal is why nothing may be sent for agent of tenant now, with its
// refusal code, or "". issued is the permit's issue time; zero for a send
// with no permit.
func (s *Server) haltRefusal(ctx context.Context, tenant, agent string, issued time.Time) (code, why string) {
	key, err := s.connectorKey(ctx, tenant)
	if err != nil {
		// Its own enrolment unread or unsealed: KIFF was never asked. Logged
		// so the refusal names its reason, as KIFF's own answer does below.
		s.log().WarnContext(ctx, "halt unknown: the connector key couldn't be read; refusing", slog.String("tenant", tenant), slog.String("agent", agent), logerr.Err(err))
		return CodeHaltUnknown, "planque couldn't check whether the owner halted this agent"
	}
	h, err := s.KIFF.HaltOf(ctx, key, agent)
	if err != nil {
		s.log().WarnContext(ctx, "halt unknown; refusing", slog.String("tenant", tenant), slog.String("agent", agent), logerr.Err(err))
		return CodeHaltUnknown, "planque couldn't check whether the owner halted this agent"
	}
	if h.Halted {
		return CodeHalted, "the owner halted this agent, or the whole account"
	}
	if h.HaltedAt != nil && !issued.IsZero() && !issued.After(*h.HaltedAt) {
		return CodeHaltedBefore, "this permit was issued before the owner's halt"
	}
	return "", ""
}

// confirmHalt is KIFF asking planque to confirm a halt: planque reads it back
// from KIFF the way its dispatch does, and answers seen only if KIFF says the
// agent (or the account) is halted from at least that time. An account with
// no enrolment here has nothing planque could send for it. Only KIFF asks:
// the ask is signed with its permit key, for this halt, for 60 seconds.
func (s *Server) confirmHalt(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	var body struct {
		Agent    string    `json:"agent"`
		HaltedAt time.Time `json:"halted_at"`
	}
	// KIFF sends exactly these two (halts/planque.go): anything else, or a
	// body that could be read two ways, is refused.
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || decodeStrict(raw, &body) != nil || body.HaltedAt.IsZero() {
		writeErr(w, http.StatusBadRequest, "the body is {agent, halted_at}")
		return
	}
	ask := permit.HaltAsk{Tenant: tenant, Agent: body.Agent, HaltedAt: body.HaltedAt}
	if s.Permits == nil || s.Permits.VerifyHaltAsk(r.Context(), r.Header.Get(permit.HaltConfirmHeader), ask) != nil {
		writeErr(w, http.StatusUnauthorized, permit.ErrHaltAsk.Error())
		return
	}
	key, err := s.connectorKey(r.Context(), tenant)
	if errors.Is(err, errNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"seen": true, "enrolled": false})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	h, err := s.KIFF.HaltOf(r.Context(), key, body.Agent)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "planque couldn't read the halt from KIFF")
		return
	}
	seen := h.Halted && h.HaltedAt != nil && !h.HaltedAt.Before(body.HaltedAt)
	writeJSON(w, http.StatusOK, map[string]any{"seen": seen, "enrolled": true})
}
