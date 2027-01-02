package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/profile"
)

// One job, one yes. A person approves a taf's rules in KIFF with one signature, over a draft that names the sign-ins the
// job uses, each as planque states it (jobConnection). planque takes nobody's word that they did: it reads the approval
// as it was signed, rebuilds what was signed from its parts, has KIFF's record of the device check the signature, and
// connects each sign-in that still stands exactly as it was named. Whoever asks it to look gives it nothing to believe.

// jobYesLasts is how long after it was given an approval may still connect: the day a sign-in is held for its tools.
const jobYesLasts = holdTTL

// jobConnection is g as a taf's draft may name it: signed in, or a browser of planque's own, which nobody signs in to; its
// tools set and in KIFF, waiting for the owner's yes. A browser is named by its sites, every one of them: where they don't
// all fit in the name, it's approved by itself, in words that say them.
// What Setup reads beside the taf's tools isn't the taf's and no Card of its draft names it, so it isn't said here. The digest
// holds it, and one yes gives it to nobody: it's registered with the rest, and KIFF makes no Card for Setup to read on
// (setupReads). Where Setup reads with every tool that was chosen, they're all said: a job that does one read is that read, and
// reads for Setup alone are never set by themselves (setupReadsAlone). ok is false for any other grant.
func (s *Server) jobConnection(g *Grant) (kiff.JobConnection, bool) {
	if g.Status != StatusPending || (!g.SignedIn && !ownBrowser(g)) || (!g.Declared && len(g.Pending) == 0) || moneyAccountOf(g) != "" {
		return kiff.JobConnection{}, false
	}
	waiting := g.Tools
	if g.Connected != nil {
		waiting = g.Pending
	}
	own := slices.ContainsFunc(waiting, func(t GrantedTool) bool { return !t.SetupReads })
	c := kiff.JobConnection{Grant: g.ID, Digest: g.Digest, App: plainWords(s.signedApp(g), 100), Account: plainWords(accountLabel(g), 320)}
	for _, t := range waiting {
		if !own || !t.SetupReads {
			c.Tools = append(c.Tools, t.Name)
		}
	}
	if len(g.Request.Profile) > 0 {
		sum, err := profile.Digest(g.Request.Profile)
		if err != nil {
			return kiff.JobConnection{}, false
		}
		c.Profile = sum
	}
	if b := g.Request.Browser; ownBrowser(g) && (b == nil || c.App != strings.Join(b.Sites, ", ")) {
		return kiff.JobConnection{}, false
	} else if ownBrowser(g) {
		c.Suggested = append([]string{}, b.Suggested...) // each is one of the sites (browserRequest); [] where its person named them all
	}
	return c, len(c.Tools) > 0 && c.App != "" && c.Digest != ""
}

// plainWords is s as a person sees it: its printable characters, at most n of them.
func plainWords(s string, n int) string {
	r := []rune(strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)))
	return strings.TrimSpace(string(r[:min(len(r), n)]))
}

// sameJobConnection says whether named, as a job's yes names it, is still now. Its suggested sites are held whole: a
// browser with one that the yes names as none, or says nothing of, isn't the connection its person was shown, whatever
// dropped the list, so it connects nothing. No list and [] are one (no site was suggested), as in what's signed
// (VersionConnecting). A yes for a browser with a suggested site drafted before planque stated them, and answered after,
// is refused so, and its person approves it again: at most a day's yeses (jobYesLasts), where a mark may have been unseen.
func sameJobConnection(now, named kiff.JobConnection) bool {
	return now.Grant == named.Grant && now.Digest == named.Digest && now.App == named.App && now.Account == named.Account && now.Profile == named.Profile &&
		slices.Equal(now.Tools, named.Tools) && slices.Equal(now.Suggested, named.Suggested)
}

// What came of each connection an approval names.
const (
	jobConnected = "connected"
	jobChanged   = "changed" // it isn't as it was read: it stays closed, alone
	jobFailed    = "failed"  // it is, and isn't connected now: ask again
)

type jobConnectionView struct {
	Grant  string `json:"grant"`
	App    string `json:"app"`
	Status string `json:"status"`
}

// connectJob connects what a draft's approval names, for whoever asksForDraft lets ask. A draft nobody approved is a 404
// that changes nothing, and asking again is safe.
func (s *Server) connectJob(w http.ResponseWriter, r *http.Request) {
	tenant, draft := r.PathValue("tenant"), r.PathValue("draft")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	yes, a, err := s.jobYes(r.Context(), tenant, draft)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !asksForDraft(me, yes) {
		s.log().WarnContext(r.Context(), "a draft's apps weren't connected: another agent's key asked", slog.String("tenant", tenant), slog.String("draft", draft))
		s.fail(w, r, apiError{http.StatusForbidden, "a taf's apps are connected by its person, or with that taf's own key: nothing was connected"})
		return
	}
	// Whoever asked may stop waiting: an app half in KIFF would then be taken back, and its sign-in with it.
	ctx := context.WithoutCancel(r.Context())
	out := make([]jobConnectionView, 0, len(yes.Connections))
	for _, c := range yes.Connections {
		out = append(out, jobConnectionView{Grant: c.Grant, App: c.App, Status: s.connectNamed(ctx, tenant, yes, c, a)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": out})
}

// asksForDraft says me may ask for the apps yes names: a person, with their own session, or the very agent the draft is
// of. Never a key that names no agent, and nothing bound to another one.
func asksForDraft(me kiff.Me, yes kiff.JobYes) bool {
	if me.AgentID == "" {
		return !me.APIKey
	}
	return me.AgentID == yes.Agent
}

// jobYes reads a draft's approval and checks it, or says why it connects nothing.
func (s *Server) jobYes(ctx context.Context, tenant, draft string) (kiff.JobYes, Approval, error) {
	none := apiError{http.StatusNotFound, "no approval of that draft connects anything"}
	key, err := s.connectorKey(ctx, tenant)
	if errors.Is(err, errNotFound) {
		return kiff.JobYes{}, Approval{}, none
	}
	if err != nil {
		// The account's key wasn't read: nothing is known of the draft, and a 404 would close its apps for good.
		s.log().WarnContext(ctx, "a draft's approval wasn't read: the account's key wasn't", slog.String("tenant", tenant), slog.String("draft", draft), logerr.Err(err))
		return kiff.JobYes{}, Approval{}, apiError{http.StatusBadGateway, "the account's key couldn't be read; ask again"}
	}
	yes, err := s.KIFF.JobYes(ctx, key, draft)
	if errors.Is(err, kiff.ErrNoJobYes) {
		return kiff.JobYes{}, Approval{}, none
	}
	if err != nil {
		s.log().WarnContext(ctx, "a draft's approval wasn't read", slog.String("tenant", tenant), slog.String("draft", draft), logerr.Err(err))
		return kiff.JobYes{}, Approval{}, apiError{http.StatusBadGateway, "KIFF couldn't say what was approved; ask again"}
	}
	refused := func(why string) (kiff.JobYes, Approval, error) {
		s.log().WarnContext(ctx, "a draft's approval refused", slog.String("tenant", tenant), slog.String("draft", draft), slog.String("reason", why))
		return kiff.JobYes{}, Approval{}, apiError{http.StatusForbidden, "that draft's approval doesn't check: nothing was connected"}
	}
	var signed struct {
		Version string `json:"version"`
	}
	signedAt, terr := time.Parse(time.RFC3339, yes.Approval.SignedAt)
	switch {
	case yes.Approval.Method != http.MethodPost || yes.Approval.URI != "/v1/me/agent-drafts/"+url.PathEscape(draft)+"/confirm":
		return refused("not_this_drafts_confirm")
	case json.Unmarshal([]byte(yes.Approval.Body), &signed) != nil || signed.Version == "" || signed.Version != kiff.VersionConnecting(yes.Inner, yes.Connections):
		return refused("another_version")
	case terr != nil || signedAt.After(s.now().Add(5*time.Minute)) || s.now().Sub(signedAt) > jobYesLasts:
		return refused("too_old")
	}
	msg := yes.Message(tenant)
	v, err := s.KIFF.VerifyDevice(ctx, key, yes.Approval.DeviceID, msg, yes.Approval.Signature, "tools.connect", "")
	if err != nil {
		s.log().WarnContext(ctx, "a draft's approval wasn't checked", slog.String("tenant", tenant), slog.String("draft", draft), logerr.Err(err))
		return kiff.JobYes{}, Approval{}, apiError{http.StatusBadGateway, "KIFF could not check the device that signed"}
	}
	if !v.Valid || v.Key != kiff.KeyCritical { // the approval key, behind the fingerprint: never the device's alone
		return refused(cmp.Or(v.Reason, "not_the_approval_key"))
	}
	return yes, Approval{DeviceID: v.DeviceID, Subject: v.Subject, DeviceName: strings.TrimSpace(v.Name), Fingerprint: v.DeviceID, Key: v.Key,
		Platform: v.Platform, Message: string(msg), Body: yes.Approval.Body, Signature: yes.Approval.Signature, SignedAt: yes.Approval.SignedAt,
		ApprovedAt: s.now().UTC(), Draft: draft}, nil
}

// connectNamed connects one connection yes names, once for the draft whose confirm was checked (a.Draft, never the id KIFF
// answers with), if it's still as named: for this account and this taf, waiting, its
// request, its app and its account as they were read.
func (s *Server) connectNamed(ctx context.Context, tenant string, yes kiff.JobYes, c kiff.JobConnection, a Approval) string {
	g, err := s.loadGrant(ctx, tenant, c.Grant)
	if errors.Is(err, errNotFound) {
		return jobChanged
	}
	if err != nil {
		return jobFailed
	}
	if g.Request.Agent != yes.Agent {
		return jobChanged
	}
	if _, err := s.expire(ctx, g); err != nil {
		return jobFailed
	}
	// Connected by this very approval: asked again, it's done, once every tool of it is in KIFF. Until then another ask
	// is still at it, and may take it back, so nobody is told it's connected. One it connected and that has changed since
	// isn't connected by it a second time.
	if slices.Contains(g.JobYeses, a.Draft) {
		switch {
		case g.registering():
			return jobFailed
		case g.Status == StatusConnected:
			return jobConnected
		}
		return jobChanged
	}
	if now, ok := s.jobConnection(g); !ok || !sameJobConnection(now, c) || s.managedClosed(g) || s.overdue(g) {
		return jobChanged
	}
	if g.Request.Connector != nil {
		if err := s.checkConnector(ctx, g); err != nil {
			s.log().WarnContext(ctx, "a job's connection wasn't checked", slog.String("grant", g.ID), logerr.Err(err))
			return jobFailed
		}
		if g.Request.Connector.Account != g.Connector.Account {
			return jobChanged
		}
	}
	if g.waitsForItsPerson(a) {
		s.log().WarnContext(ctx, "a job's connection refused: its sign-in is somebody else's", slog.String("grant", g.ID))
		return jobFailed
	}
	// Written with what connects it, in the same save, and taken back if that fails: a yes that connected nothing isn't
	// used, and is never answered as if it had.
	had := g.JobYeses
	g.JobYeses = append(slices.Clone(had), a.Draft)
	if g.Connected != nil {
		err = s.addTools(ctx, g, a)
	} else {
		g.Approval = &a
		g.event(s.now(), "tools approved with the job's rules "+a.Who())
		err = s.connect(ctx, g, "")
	}
	if err != nil {
		s.log().WarnContext(ctx, "a job's connection failed", slog.String("grant", g.ID), logerr.Err(err))
		g.JobYeses = had
		if err := s.saveGrant(ctx, g); err != nil {
			s.log().WarnContext(ctx, "a job's connection: the grant's record wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
		}
		return jobFailed
	}
	return jobConnected
}
