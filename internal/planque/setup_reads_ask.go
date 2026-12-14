package planque

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/oauth"
)

// Setup's reads asked again on a connected grant (the re-ask): the asking
// agent asks, and nothing more, for the reads it already has on the grant,
// when KIFF's Card for them has closed, as an unknown tool's read is until a
// person says it only reads. The owner's approve of it, signed on their
// device, re-issues Setup's read Card at KIFF, and is where they may say a
// read only reads: kinds and kinds_said in that signed body, which planque
// passes to KIFF as it was signed and never judges itself. A re-ask adds no
// tool, no use and no entry, and the grant's own approval stays as it was.

// SetupReadsAsk is a re-ask waiting for the owner's approve.
type SetupReadsAsk struct {
	// ID is planque's id of the re-ask, which KIFF's digest binds.
	ID string `json:"id"`
	// Tools are KIFF's names of every Setup read on the grant, sorted: the
	// Card is re-issued whole, so asking for one read never drops another.
	Tools []string `json:"tools"`
	// Asked are the names the agent asked for, as it gave them.
	Asked   []string  `json:"asked"`
	By      string    `json:"by"`
	Session string    `json:"session,omitempty"`
	At      time.Time `json:"at"`
	Digest  string    `json:"digest"`
}

// setupReadsAskTTL is how long a re-ask waits for the owner, as a request
// nobody approved: past it, the approve is refused and the agent asks again.
const setupReadsAskTTL = 24 * time.Hour

// setupReadsAskKind names the digest's form; KIFF computes the same
// (kiff/cloud setupReadsAskDigest).
const setupReadsAskKind = "planque.setup-reads-ask.v1"

// setupReadsAskDigest is what the owner's approve of a re-ask names: the
// account, the grant, the reads (in any order) and the re-ask's id.
func setupReadsAskDigest(tenant, grant string, tools []string, id string) string {
	sorted := slices.Clone(tools)
	slices.Sort(sorted)
	sum := sha256.Sum256([]byte(setupReadsAskKind + "\n" + tenant + "\n" + grant + "\n" + strings.Join(sorted, ",") + "\n" + id))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// setupReadsOf is KIFF's names of g's Setup reads, sorted.
func setupReadsOf(g *Grant) []string {
	var out []string
	for _, t := range g.Tools {
		if t.SetupReads && t.ReadOnly {
			out = append(out, t.Name)
		}
	}
	slices.Sort(out)
	return out
}

// setupReadsAskRefusal is why names can't be asked for again on g, or "":
// each must be one of g's Setup reads (by the vendor's tool name or KIFF's),
// read-only as connected, and still read-only in the server's list.
func setupReadsAskRefusal(g *Grant, names []string) string {
	if msg := setupReadNames(names); msg != "" {
		return msg
	}
	for _, n := range names {
		i := slices.IndexFunc(g.Tools, func(t GrantedTool) bool { return t.Tool == n || t.Name == n })
		if i < 0 {
			return "this connection has no tool named " + n + ": only Setup's reads it already has are asked for again"
		}
		t := g.Tools[i]
		if !t.SetupReads || !t.ReadOnly {
			return n + " isn't one of Setup's reads on this connection: only those are asked for again, and nothing else"
		}
		if c := slices.IndexFunc(g.Catalog, func(c CatalogTool) bool { return c.Name == t.Tool }); c >= 0 && !g.Catalog[c].ReadOnly {
			return notReadOnly(g, n)
		}
	}
	return ""
}

// askSetupReads is POST …/grants/{id}/setup-reads: the asking agent's
// re-ask, {setup_reads, session}. The agent comes from its key alone.
func (s *Server) askSetupReads(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	body, err := readBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var req struct {
		SetupReads []string `json:"setup_reads"`
		Session    string   `json:"session"`
	}
	if err := decodeStrict(body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if !askedInOK(req.Session) {
		writeErr(w, http.StatusBadRequest, askedInWant)
		return
	}
	g, err := s.loadGrant(r.Context(), tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !mayAct(me, g) {
		writeErr(w, http.StatusForbidden, "only the agent that asked for this grant, or for one an account key asked, its taf or the account's Setup, may ask for its reads again")
		return
	}
	_, _ = s.expire(r.Context(), g)
	if s.overdue(g) {
		writeErr(w, http.StatusConflict, "this grant's deadline passed: its sign-in is being revoked")
		return
	}
	if g.Status != StatusConnected || !g.SignedIn || g.registering() {
		writeErr(w, http.StatusConflict, "only a connected grant whose sign-in planque holds asks for Setup's reads again; this one is "+g.Status)
		return
	}
	if msg := setupReadsAskRefusal(g, req.SetupReads); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	id := "sra_" + oauth.Random(12)
	tools := setupReadsOf(g)
	g.SetupReadsAsk = &SetupReadsAsk{ID: id, Tools: tools, Asked: slices.Clone(req.SetupReads), By: me.AgentID, Session: req.Session,
		At: s.now(), Digest: setupReadsAskDigest(g.Tenant, g.ID, tools, id)}
	g.event(s.now(), "Setup asked for its reads again, waiting for the owner: "+strings.Join(req.SetupReads, ", "))
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": g.ID, "status": "reads_pending", "setup_reads": req.SetupReads, "digest": g.SetupReadsAsk.Digest})
}

// setupReadsAskView is a waiting re-ask as the owner's apps read it.
type setupReadsAskView struct {
	Tools  []string `json:"tools"`
	Digest string   `json:"digest"`
}

// pendingSetupReadsAsk is g's re-ask while it waits, or nil.
func (s *Server) pendingSetupReadsAsk(g *Grant) *SetupReadsAsk {
	a := g.SetupReadsAsk
	if a == nil || s.now().Sub(a.At) > setupReadsAskTTL || g.Status != StatusConnected {
		return nil
	}
	return a
}

// approveSetupReadsAsk is the owner's signed approve of g's re-ask: KIFF
// re-issues Setup's read Card on it, with the approve's body as signed, the
// person's kinds in it. Refused by KIFF, the re-ask stays, and says why.
func (s *Server) approveSetupReadsAsk(w http.ResponseWriter, r *http.Request, sr signedRequest, g *Grant, kinds, said map[string]string) {
	a := s.pendingSetupReadsAsk(g)
	if a == nil {
		writeErr(w, http.StatusConflict, "Setup's reads asked again on this connection are no longer waiting: it asks again")
		return
	}
	if !g.SignedIn || g.registering() {
		writeErr(w, http.StatusConflict, "this grant is "+g.Status)
		return
	}
	if (len(kinds) > 0) != (len(said) > 0) {
		writeErr(w, http.StatusBadRequest, "kinds go with kinds_said, the digest of the lines read for them, or neither")
		return
	}
	for tool := range kinds {
		if !slices.Contains(a.Tools, tool) {
			writeErr(w, http.StatusBadRequest, "a kind names "+tool+", which isn't one of the reads asked again")
			return
		}
	}
	if !slices.Equal(setupReadsOf(g), a.Tools) {
		writeErr(w, http.StatusConflict, "Setup's reads on this connection changed since they were asked for again: it asks again")
		return
	}
	key, err := s.connectorKey(r.Context(), g.Tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	reader := g.Request.AskedBy
	if g.Proposer != "" {
		reader = g.Proposer
	}
	req := kiff.SetupReads{Agent: reader, Grant: g.ID, Tools: a.Tools, Reask: a.ID}
	req.Approval.DeviceID, req.Approval.Message, req.Approval.Body, req.Approval.Signature = sr.approval.DeviceID, sr.approval.Message, sr.approval.Body, sr.approval.Signature
	req.Approval.Request = sr.approval.Request
	if err := s.KIFF.IssueSetupReads(r.Context(), key, req); err != nil {
		s.log().WarnContext(r.Context(), "setup reads asked again not issued", slog.String("grant", g.ID), logerr.Err(err))
		writeErr(w, http.StatusBadGateway, "KIFF didn't set Setup's reads up again: "+err.Error())
		return
	}
	g.SetupReadsAsk = nil
	what := "Setup's reads approved again " + sr.approval.Who()
	if len(kinds) > 0 {
		what += ", with the owner saying which only read"
	}
	g.event(s.now(), what)
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(r, g))
}
