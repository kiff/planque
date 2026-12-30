package planque

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// A held send, handed to the person. A step's first send to the grant's sites that the send fence
// holds is kept paused by the worker (browser.HoldContract), and planque
// makes it a hand-over by itself: the session is kept as the grant's view,
// as hostedHand keeps it, with the hold's digest and where it goes. The
// person sees the page, held still, and what its request would send, read
// from the request's own body; Send it lets that exact request go, once,
// within ten minutes of the hold, and only from a view opened for it. The
// taf has no tool that releases it: it reads sent, declined or expired with
// browse_hand_result. The view takes scrolling only, keeps no sign-in, and
// the grant's events keep the digest and the origin, never a body, a value
// or a page's words. A held send whose body can't be shown, or that's tied
// to a password on the page, is failed by the worker and only listed for
// the person, once, with OK (sendNotShown).

// The kinds of a hand-over that tafs cloud lists apart from "Your turn".
const (
	kindSend         = "send"
	kindSendNotShown = "send_not_shown"
)

// How a held send ended with nothing sent, besides the person's Don't send
// or Not now: the taf reads it with expired, and the view names it.
const (
	sendLapsed = "lapsed"
	sendGaveUp = "gave_up"
	sendMoved  = "moved"
	// sendNotKnown: the release answered an error of its own, so whether it went can't be told. Its call's record keeps the
	// send let go and no end, so it's never said to have lapsed.
	sendNotKnown = "not_known"
)

// handSend is what a held send's hand-over keeps of the request: what it is
// and where it goes, by what it is, and its digest. Never its body.
type handSend struct {
	Method string `json:"method"`
	Origin string `json:"origin"`
	Digest string `json:"digest"`
}

// sendOrigin is a held send's origin as planque gives it: https://host,
// with :port only when it isn't 443, and its host; false when it isn't an
// https origin.
func sendOrigin(raw string) (origin, host string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return "", "", false
	}
	host = strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		return "", "", false
	}
	origin = "https://" + host
	if p := u.Port(); p != "" && p != "443" {
		origin += ":" + p
	}
	return origin, host, true
}

// holdsSends says a hosted act asks its worker to keep a held send paused
// for the person: only while the hosted hand-over is offered, of a worker
// that resumes sessions and reports HoldContract (or runs in this process,
// built with this planque's).
func (s *Server) holdsSends(ctx context.Context) bool {
	if !s.HostedHand {
		return false
	}
	if _, ok := s.Browser.(browser.Resumer); !ok {
		return false
	}
	if _, reads := s.Browser.(contractReader); !reads {
		return true
	}
	state, n := s.workerState(ctx)
	return state == workerCurrent && n >= browser.HoldContract
}

// sendsGPC is whether a hosted session for tenant sends Global Privacy
// Control (browser.Start.GPC), asked at every hosted start: a taf's call,
// its pay, the sign-in view and a hand-over. Only with the account's yes from tafs cloud
// (gpc.go), and only on a worker of GPCContract, since an older one refuses
// the field. A worker that can't report its contract (in-process) takes it.
func (s *Server) sendsGPC(ctx context.Context, tenant string) bool {
	if s.GPC == nil || !s.GPC.Yes(ctx, tenant) {
		return false
	}
	if _, reads := s.Browser.(contractReader); !reads {
		return true
	}
	state, n := s.workerState(ctx)
	return state == workerCurrent && n >= browser.GPCContract
}

// saysNoSignIn is whether a hosted start may say that its state holds nobody's
// sign-in (browser.Start.NoSignIn): only to a worker of NoSignInContract, since
// an older one refuses the field. A worker that can't report its contract
// (in-process) takes it.
func (s *Server) saysNoSignIn(ctx context.Context) bool {
	if _, reads := s.Browser.(contractReader); !reads {
		return true
	}
	state, n := s.workerState(ctx)
	return state == workerCurrent && n >= browser.NoSignInContract
}

// hostedCall is a hosted call's browser: its lease and whether a held send's
// hand-over kept its session past the call (kept), which then neither seals
// nor closes it.
type hostedCall struct {
	lease *browserLease
	kept  bool
	// run: the session, and the lease, are kept for the call's run
	// (browser_run.go).
	run bool
	// waits: the session holds a request of its page's own script for the
	// run's next call (own_send.go), kept with it.
	waits bool
}

// handSend keeps a step's held send for the person: the session is kept as
// the grant's view of kind send, the lease held until the hold's window
// ends, and the taf's answer names the hand-over. False, with the hold
// dropped, when it can't be kept: the step then answers as a held send
// always has.
func (s *Server) handSend(ctx context.Context, g *Grant, p permit.Permit, call *hostedCall, sess browser.Session, held *browser.HeldSendError, page browser.Page) (string, bool) {
	holder, ok := sess.(browser.Holder)
	if call == nil || !ok || held.Hold == "" || held.Digest == "" {
		// Said, as every other way it isn't handed is: what it lacked.
		s.log().WarnContext(ctx, "a held send wasn't handed over: "+notHandable(call == nil, !ok, held), slog.String("grant", g.ID))
		return "", false
	}
	drop := func(why string) (string, bool) {
		s.log().WarnContext(ctx, "a held send wasn't handed over: "+why, slog.String("grant", g.ID))
		_ = holder.Drop(context.WithoutCancel(ctx), held.Hold)
		return "", false
	}
	origin, _, ok := sendOrigin(held.Origin)
	if !ok {
		return drop("its origin isn't one")
	}
	now := s.now()
	expires := now.Add(browser.HoldWindow)
	if err := s.holdBrowserLease(ctx, call.lease, expires); err != nil {
		return drop("the account's browser couldn't be held for it")
	}
	// It waits for its person with its sites given back (browser_rest.go):
	// the paused request stays where it is, in the browser.
	var sent browser.Pace
	if paced, ok := sess.(browser.Paced); ok {
		sent = paced.Sent()
	}
	if _, _, err := s.restSession(ctx, sess, call.lease, sent, expires); err != nil {
		return drop("its browser couldn't rest until the person answers")
	}
	id := "hh_" + rand.Text()
	send := &handSend{Method: held.Method, Origin: origin, Digest: held.Digest}
	if err := s.keepHandAt(ctx, pkHostedHand(g.ID, id), chromeHand{Tenant: g.Tenant, Grant: g.ID, Opened: now, Op: p.Op, Site: browser.Site(page.URL), Send: send, Hand: id, AgentRun: p.Run}); err != nil {
		return drop("the hand-over couldn't be kept")
	}
	rec := signInRecord{Session: sess.ID(), Site: browser.Site(page.URL), Expires: expires, OpenedAt: now.UTC(), SiteAt: time.Now().UTC(), Lease: call.lease,
		Hand: id, Kind: kindSend, Hold: held.Hold, Send: send}
	if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skBrowserSignIn(g.ID), Ver: 1, TTL: expires.Add(time.Minute).Unix()}, rec, store.Cond{NotExists: true}); err != nil {
		_, _, _ = s.KV.Delete(ctx, pkHostedHand(g.ID, id), "-")
		return drop("the grant's view couldn't be kept")
	}
	call.kept = true
	g.event(now, "a send to "+origin+" was held and handed to the person ("+digestShort(held.Digest)+")")
	_ = s.saveGrant(ctx, g)
	return id, true
}

// notHandable is why a held send can't be handed at all, for the log.
func notHandable(noCall, noHolder bool, held *browser.HeldSendError) string {
	switch {
	case noCall:
		return "the call keeps no session for it"
	case noHolder:
		return "its session keeps no held send"
	case held.Hold == "":
		return "the worker named no hold"
	}
	return "the worker named no digest"
}

// heldClockSkew is how far the worker's clock may be behind planque's when
// a hold's time is checked against a step's start.
const heldClockSkew = 2 * time.Second

// heldFromSession fills a step's held send that the worker answered without
// its hold (its step ended as the hold was being decided, so the answer
// went before the hold's id and digest were written into it) from the
// session's open hold: only that hold, only when it's the same method to
// the same origin, and only with both its id and its digest. What the
// person is then shown and releases is the worker's own view of that hold,
// as for any hand-over.
func (s *Server) heldFromSession(ctx context.Context, g *Grant, sess browser.Session, held *browser.HeldSendError, since time.Time) {
	h, ok := sess.(browser.Holder)
	if !ok {
		return
	}
	v, err := h.Held(ctx)
	if err != nil || v.Hold == "" || v.Digest == "" || !strings.EqualFold(v.Method, held.Method) || v.Origin != held.Origin {
		return
	}
	// Only a hold made during this step: a run's session outlives its call,
	// so an older one is never taken for the step's (the worker's clock
	// against planque's, within heldClockSkew).
	if v.Held.Before(since.Add(-heldClockSkew)) {
		return
	}
	held.Hold, held.Digest = v.Hold, v.Digest
	s.log().InfoContext(ctx, "a held send's hold was read from its session: the step's answer didn't name it", slog.String("grant", g.ID))
}

// digestShort is the first 12 hex characters of a hold's digest: what the
// grant's events name a held send by.
func digestShort(d string) string {
	if len(d) > 12 {
		return "digest " + d[:12]
	}
	return "digest " + d
}

// holdBrowserLease keeps l held until until: a held send's hand-over holds
// the account's browser for its window, and its sites' leases where its
// session doesn't rest (browser_rest.go).
func (s *Server) holdBrowserLease(ctx context.Context, l *browserLease, until time.Time) error {
	if l == nil {
		return errors.New("no lease")
	}
	// The window past what the call's hold pays for is held first: KIFF
	// refusing it keeps nothing longer (browser_holds.go).
	if err := s.holdHandWindow(ctx, l, until); err != nil {
		return err
	}
	if err := s.holdLeaseAt(ctx, l.PK, l.SK, &l.Ver, until); err != nil {
		return err
	}
	if l.Sites != nil {
		for i := range l.Sites.Held {
			h := &l.Sites.Held[i]
			if err := s.holdLeaseAt(ctx, pkSite(h.Domain), skSiteLease, &h.Ver, until); err != nil {
				return err
			}
		}
	}
	return nil
}

// holdLeaseAt moves the lease kept under pk, sk, at version *ver, to until:
// only while it's still the one held at *ver.
func (s *Server) holdLeaseAt(ctx context.Context, pk, sk string, ver *int64, until time.Time) error {
	it, found, err := s.KV.Get(ctx, pk, sk)
	if err != nil {
		return err
	}
	if !found || it.Ver != *ver {
		return errors.New("the lease was taken")
	}
	at := *ver
	next := store.Item{PK: pk, SK: sk, Doc: it.Doc, Ver: at + 1, Lease: until.UnixMilli(), TTL: until.Add(time.Hour).Unix()}
	if err := s.KV.Put(ctx, next, store.Cond{Ver: &at}); err != nil {
		return err
	}
	*ver = at + 1
	return nil
}

// heldNotice is a held send the person can't be shown, listed once: its
// request was failed by the worker, and Needs you says so with OK only.
type heldNotice struct {
	Grant   string    `json:"grant"`
	Hand    string    `json:"hand"`
	Site    string    `json:"site"`
	Origin  string    `json:"origin"`
	Since   time.Time `json:"since"`
	Expires time.Time `json:"expires"`
}

func skHeldNotice(grant, hand string) string { return "HELDNOTICE#" + grant + "#" + hand }

// sendNotShown lists a held send the worker failed because it can't be
// shown (browser.UnshownUnreadable, browser.UnshownPassword), for the
// hold's window, and keeps its event. Nothing of the request is kept.
func (s *Server) sendNotShown(ctx context.Context, g *Grant, held *browser.HeldSendError, page browser.Page) {
	origin, _, ok := sendOrigin(held.Origin)
	if !ok {
		return
	}
	now := s.now()
	n := heldNotice{Grant: g.ID, Hand: "hn_" + rand.Text(), Site: browser.Site(page.URL), Origin: origin, Since: now.UTC(), Expires: now.Add(browser.HoldWindow).UTC()}
	if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skHeldNotice(g.ID, n.Hand), Ver: 1, TTL: n.Expires.Add(time.Minute).Unix()}, n, store.Cond{NotExists: true}); err != nil {
		s.log().WarnContext(ctx, "a held send that can't be shown wasn't listed", slog.String("grant", g.ID), logerr.Err(err))
	}
	g.event(now, "a send to "+origin+" was held and failed: it can't be shown to the person ("+held.Unshown+"), so it was never handed over")
}

// heldSendAnswer is the taf's answer to a step whose send was held: as the
// fence always answered, and, when it's handed to the person, the hand.
func (s *Server) heldSendAnswer(ctx context.Context, g *Grant, step, ran int, held *browser.HeldSendError, hand string) map[string]any {
	why := fmt.Sprintf("step %d: the page tried to send (%s to %s), and planque held it before it left the browser; a send like it isn't one this connection makes", step, held.Method, held.Origin)
	switch {
	case hand != "":
		why = fmt.Sprintf("step %d: the page tried to send (%s to %s), and planque held it before it left the browser. It's handed to the person, who sees what it would send and sends it exactly as held, or not; nothing has left yet", step, held.Method, held.Origin)
	case held.Unshown != "":
		why = fmt.Sprintf("step %d: the page tried to send (%s to %s), and planque held it and failed it: its request can't be shown to the person (%s), so it wasn't sent and is never handed over; the person is told", step, held.Method, held.Origin, unshownWhy(held.Unshown))
	}
	res := browserRefusal(browser.CodeHeldSend, why, ran > 0)
	sc := res["structuredContent"].(map[string]any)
	sc["steps_run"] = ran
	sc["held"] = map[string]any{"method": held.Method, "origin": held.Origin}
	if hand != "" {
		sc["state"] = "handed"
		return giveBack(res, "The person decides on their phone, within "+browser.HoldWindow.String()+" of the hold. End your turn now and tell them a send waits for them; once they write that they've answered, read it with "+grantToolName(g, browseHandResult)+" and this hand. You can't send it yourself, and a new act is held again.",
			"hand", hand)
	}
	if held.Unshown != "" {
		sc["unshown"] = held.Unshown
	}
	return res
}

func unshownWhy(code string) string {
	if code == browser.UnshownPassword {
		return "it's tied to a password field on the page"
	}
	return "its body isn't one planque reads in full"
}

// sendView is what the view of a held send shows: where it goes, and its
// fields as the worker read them from the paused request.
type sendView struct {
	Digest string              `json:"digest"`
	Method string              `json:"method"`
	Origin string              `json:"origin"`
	To     string              `json:"to"`
	Path   string              `json:"path"`
	Fields []browser.HeldField `json:"fields"`
	Query  []browser.HeldField `json:"query,omitempty"`
}

// heldView reads the hold rec names from its session: the view's fields, as
// the worker reads them from the paused request, never from the page. An
// error is why the hold is gone (endSend's reason).
func (s *Server) heldView(ctx context.Context, rec *signInRecord) (sendView, string, error) {
	resumer, ok := s.Browser.(browser.Resumer)
	if !ok || rec.Send == nil {
		return sendView{}, sendGaveUp, errors.New("no browser")
	}
	sess, err := resumer.Resume(ctx, rec.Session)
	if err != nil {
		return sendView{}, sendGaveUp, err
	}
	holder, ok := sess.(browser.Holder)
	if !ok {
		return sendView{}, sendGaveUp, errors.New("the browser keeps no held send")
	}
	hv, err := holder.Held(ctx)
	if errors.Is(err, browser.ErrHeldLapsed) {
		return sendView{}, sendLapsed, err
	} else if err != nil {
		return sendView{}, sendGaveUp, err
	}
	// The hold this view was made for, and no other.
	if hv.Hold != rec.Hold || subtle.ConstantTimeCompare([]byte(hv.Digest), []byte(rec.Send.Digest)) != 1 {
		return sendView{}, sendGaveUp, errors.New("another hold")
	}
	_, to, _ := sendOrigin(rec.Send.Origin)
	return sendView{Digest: rec.Send.Digest, Method: rec.Send.Method, Origin: rec.Send.Origin, To: to, Path: hv.Path, Fields: hv.Fields, Query: hv.Query}, "", nil
}

// claimSend takes the held send rec names for one answer: a conditional
// write on the grant's view, which only one answer wins. False when another
// answer took it, or the view is gone or another's.
func (s *Server) claimSend(ctx context.Context, g *Grant, rec *signInRecord) bool {
	var cur signInRecord
	it, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skBrowserSignIn(g.ID), &cur)
	if err != nil || cur.Kind != kindSend || cur.Hand != rec.Hand || cur.Hold != rec.Hold || cur.Answering {
		return false
	}
	cur.Answering = true
	return putDoc(ctx, s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: it.TTL}, cur, store.Cond{Ver: &it.Ver}) == nil
}

// endSend ends a held send's hand-over with nothing sent: the hold dropped,
// the session closed, nothing sealed, and the taf told why (outcome
// declined, or expired with why). It answers only once it has claimed it;
// an answer that already holds the claim calls endClaimed.
func (s *Server) endSend(ctx context.Context, g *Grant, rec *signInRecord, outcome, why string) {
	if !s.claimSend(context.WithoutCancel(ctx), g, rec) {
		return
	}
	s.endClaimed(ctx, g, rec, outcome, why)
}

// endClaimed is endSend for the answer that holds the claim.
func (s *Server) endClaimed(ctx context.Context, g *Grant, rec *signInRecord, outcome, why string) {
	ctx = context.WithoutCancel(ctx)
	if r, ok := s.Browser.(browser.Resumer); ok && rec.Session != "" {
		if sess, err := r.Resume(ctx, rec.Session); err == nil {
			if h, ok := sess.(browser.Holder); ok {
				_ = h.Drop(ctx, rec.Hold)
			}
		}
	}
	_ = s.settleHandAt(ctx, pkHostedHand(g.ID, rec.Hand), outcome, why, nil)
	s.dropSignIn(ctx, g)
	origin := ""
	if rec.Send != nil {
		origin = rec.Send.Origin
	}
	switch {
	case outcome == handDeclined:
		g.event(s.now(), "the person didn't send the held request to "+origin+"; nothing was sent")
	case why == sendLapsed:
		g.event(s.now(), "the held send to "+origin+" lapsed; nothing was sent")
	case why == sendNotKnown:
		g.event(s.now(), "the held send to "+origin+" was let go and its browser couldn't say whether it went; its site's own record says")
	case why == sendMoved:
		g.event(s.now(), "the held send to "+origin+" was dropped: its page moved to a payment or off the connection's sites; nothing was sent")
	default:
		g.event(s.now(), "the held send to "+origin+" was dropped: its page stopped waiting for it; nothing was sent")
	}
	_ = s.saveGrant(ctx, g)
}

// sendHeld lets the held send rec names go, as it was held, once: only with
// the hold's digest, from a view opened for this hold, within its window.
// It answers the page after, or why nothing was sent (a sendLapsed,
// sendGaveUp or sendMoved reason, "mismatch", or "waits": another session is
// on its site, and the hold stays as it was for the same yes to ask again).
func (s *Server) sendHeld(ctx context.Context, g *Grant, rec *signInRecord, digest string) (*browser.Page, string) {
	if rec.Send == nil || rec.TokenSHA256 == "" {
		return nil, "unviewed"
	}
	resumer, ok := s.Browser.(browser.Resumer)
	if !ok {
		s.endSend(ctx, g, rec, handExpired, sendGaveUp)
		return nil, sendGaveUp
	}
	sess, err := resumer.Resume(ctx, rec.Session)
	if err != nil {
		s.endSend(ctx, g, rec, handExpired, sendGaveUp)
		return nil, sendGaveUp
	}
	// A page that pays, or left the grant's sites, sends nothing.
	if why, ended := s.handOnPaymentPage(ctx, g, sess, rec); ended {
		return nil, sendMoved
	} else if why != "" {
		// Not checked now: nothing is sent, and the hold stays for a retry.
		return nil, "unchecked"
	}
	// Its site is taken first, inside the person's yes: another call may be
	// on it (browser_rest.go). The record keeps the lease as it rests, so
	// whatever ends the hold has no site to give back.
	var lease browserLease
	if rec.Lease != nil {
		lease = *rec.Lease
	}
	rested := lease.Rests != nil
	if rested {
		left, err := s.untilFree(ctx, s.waitEndAt(ctx, rec.Expires), func() (time.Duration, error) { return s.retakeSites(ctx, &lease, s.callLeaseUntil(ctx)) })
		switch {
		case errors.Is(err, errBrowserBusy):
			s.log().InfoContext(ctx, "a held send waits for its site", slog.String("grant", g.ID), slog.Int("left", int(left/time.Second)))
			return nil, "waits"
		case err != nil:
			return nil, "unchecked"
		}
		defer func() { s.dropSiteLeases(context.WithoutCancel(ctx), lease.Sites) }()
	}
	// One answer only: a second Send it, or a Don't send at the same moment,
	// finds it taken and sends nothing.
	if !s.claimSend(ctx, g, rec) {
		return nil, "taken"
	}
	if subtle.ConstantTimeCompare([]byte(digest), []byte(rec.Send.Digest)) != 1 {
		// Any other digest sends nothing, and the hold is failed.
		s.endClaimed(ctx, g, rec, handExpired, sendGaveUp)
		return nil, "mismatch"
	}
	if !s.now().Before(rec.Expires) {
		s.endClaimed(ctx, g, rec, handExpired, sendLapsed)
		return nil, sendLapsed
	}
	holder, ok := sess.(browser.Holder)
	if !ok {
		s.endClaimed(ctx, g, rec, handExpired, sendGaveUp)
		return nil, sendGaveUp
	}
	if err := s.wakeSession(ctx, sess, &lease, rec.Expires); err != nil {
		s.log().WarnContext(ctx, "a held send's browser didn't wake", slog.String("grant", g.ID), logerr.Err(err))
		s.endClaimed(ctx, g, rec, handExpired, sendGaveUp)
		return nil, sendGaveUp
	}
	// Written on the call's own record before the request goes, which outlives the view: whatever ends this before its end
	// is written, the send is never said to have lapsed. A record that can't take it sends nothing: the hold ends there, and
	// the person is told so truly.
	if err := s.noteSendLetGo(ctx, g, rec); err != nil {
		s.log().WarnContext(ctx, "a held send wasn't let go: its call's record couldn't say so first", slog.String("grant", g.ID), logerr.Err(err))
		s.endClaimed(ctx, g, rec, handExpired, sendGaveUp)
		return nil, sendGaveUp
	}
	page, err := holder.Release(ctx, rec.Hold, digest)
	if rested {
		// The send was the one thing its yes was for: the site goes back,
		// with the page it loaded there, if it loaded one.
		if _, _, rerr := s.restSession(context.WithoutCancel(ctx), sess, &lease, nil, rec.Expires); rerr != nil {
			s.log().WarnContext(ctx, "a sent send's browser didn't rest: its sites wait the longest spacing", slog.String("grant", g.ID), logerr.Err(rerr))
		}
	}
	switch {
	case errors.Is(err, browser.ErrHeldLapsed):
		s.noteNothingWent(ctx, g, rec)
		s.endClaimed(ctx, g, rec, handExpired, sendLapsed)
		return nil, sendLapsed
	case errors.Is(err, browser.ErrHeldMismatch):
		s.noteNothingWent(ctx, g, rec)
		s.endClaimed(ctx, g, rec, handExpired, sendGaveUp)
		return nil, "mismatch"
	case errors.Is(err, browser.ErrHeldGone):
		// The worker answers a release that didn't send as gone.
		s.log().WarnContext(ctx, "a held send's release sent nothing", slog.String("grant", g.ID), logerr.Err(err))
		s.noteNothingWent(ctx, g, rec)
		s.endClaimed(ctx, g, rec, handExpired, sendGaveUp)
		return nil, sendGaveUp
	case err != nil:
		// Any other answer, its answer lost among them, can't say whether it went.
		s.log().WarnContext(ctx, "a held send's release answered an error: whether it went can't be told", slog.String("grant", g.ID), logerr.Err(err))
		s.endClaimed(ctx, g, rec, handExpired, sendNotKnown)
		return nil, sendNotKnown
	}
	if err := s.settleHandAt(context.WithoutCancel(ctx), pkHostedHand(g.ID, rec.Hand), handSent, "", &page); err != nil {
		// Sent is the one end nothing else can write again: its call's record keeps the send let go, so it reads unknown.
		s.log().ErrorContext(ctx, "a held send went and its end wasn't written", slog.String("grant", g.ID), slog.String("hand", rec.Hand), logerr.Err(err))
	}
	s.dropSignIn(context.WithoutCancel(ctx), g)
	g.event(s.now(), "the person sent the held request to "+rec.Send.Origin+" ("+digestShort(rec.Send.Digest)+")")
	_ = s.saveGrant(context.WithoutCancel(ctx), g)
	return &page, ""
}

// sendHand is the phone's signed Send it on a held send's hand-over: POST
// …/grants/{id}/hands/{hand}/send, body {digest}, the digest its view
// showed. It answers {sent: true}, or 409 with why nothing was sent.
func (s *Server) sendHand(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	// The body the signature covers: {digest}, and the nonce a signed
	// request may carry so it's never the same twice.
	var req struct {
		Digest string `json:"digest"`
		Nonce  string `json:"nonce"`
	}
	if err := decodeStrict(sr.body, &req); err != nil || req.Digest == "" || len(req.Digest) > 128 {
		writeErr(w, http.StatusBadRequest, "the body is {digest}, the one the view showed")
		return
	}
	g, open, status, why := s.openHand(r, sr)
	if why != "" {
		writeErr(w, status, why)
		return
	}
	s.answerSend(w, r, g, open, req.Digest)
}

// answerSend writes Send it's answer, in the person's language.
func (s *Server) answerSend(w http.ResponseWriter, r *http.Request, g *Grant, rec *signInRecord, digest string) {
	_, l := speech(r, g)
	if rec.Kind != kindSend {
		writeErr(w, http.StatusConflict, "this hand-over isn't a held send")
		return
	}
	page, why := s.sendHeld(r.Context(), g, rec, digest)
	switch why {
	case "unviewed":
		writeErr(w, http.StatusConflict, "this send can be sent only from its view")
		return
	case "unchecked":
		writeErr(w, http.StatusConflict, "the page couldn't be checked, so nothing was sent; try again in a moment")
		return
	case "waits":
		// Nothing was sent, and the person's yes stands: the view asks again
		// by itself until the site is free or the hold ends.
		writeJSON(w, http.StatusConflict, map[string]any{"sent": false, "code": codeSendWaits, "retry_after": sendWaitsRetry, "words": l.SendWaits})
		return
	case "taken":
		writeErr(w, http.StatusGone, "this send is already answered")
		return
	}
	_, to, _ := sendOrigin(rec.Send.Origin)
	if page == nil && why == sendNotKnown {
		// Let go, and its answer lost: it may have reached the site, so it's never said not to have been sent.
		writeJSON(w, http.StatusConflict, map[string]any{"sent": false, "code": codeSendNotKnown, "title": l.SendNotKnown, "words": l.SendNotKnownNote})
		return
	}
	if page == nil {
		writeJSON(w, http.StatusConflict, map[string]any{"sent": false, "code": notSentCode(why), "title": l.NotSent, "words": notSentWords(l, rec, why)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sent": true, "title": l.SentTitle(to), "words": l.SentNote})
}

// codeSendWaits is Send it's answer while another session is on the send's
// site; sendWaitsRetry, in how many seconds the same yes asks again.
const (
	codeSendWaits  = "send_waits"
	sendWaitsRetry = 2
)

// codeSendNotKnown is Send it's answer where the request was let go and nobody can say whether it reached the site: the app
// says so, and never that nothing was sent.
const codeSendNotKnown = "send_not_known"

// notSentCode is how a Send it that sent nothing is named to the app.
func notSentCode(why string) string {
	switch why {
	case sendLapsed:
		return "held_lapsed"
	case sendMoved:
		return "held_moved"
	case "mismatch":
		return "held_mismatch"
	}
	return "held_gone"
}

// notSentWords is the view's line for a send that wasn't sent.
func notSentWords(l words.Lines, rec *signInRecord, why string) string {
	switch why {
	case sendLapsed:
		return l.NotSentLapsed(rec.Expires.UTC().Format("15:04") + " UTC")
	case sendMoved:
		return l.NotSentMoved
	}
	return l.NotSentGaveUp
}

// sendNotices are the account's held sends that can't be shown, as Needs
// you lists them, the lapsed ones left out.
func (s *Server) sendNotices(ctx context.Context, tenant string, now time.Time) []heldNotice {
	items, err := s.KV.Query(ctx, tenantPK(tenant), "HELDNOTICE#")
	if err != nil {
		return nil
	}
	var out []heldNotice
	for _, it := range items {
		var n heldNotice
		if json.Unmarshal(it.Doc, &n) != nil || !now.Before(n.Expires) {
			continue
		}
		out = append(out, n)
	}
	return out
}

// clearNotice is the phone's OK on a held send that couldn't be shown: true
// when hand was one of g's notices, now gone.
func (s *Server) clearNotice(ctx context.Context, g *Grant, hand string) bool {
	if !strings.HasPrefix(hand, "hn_") {
		return false
	}
	var n heldNotice
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skHeldNotice(g.ID, hand), &n); err != nil || n.Grant != g.ID {
		return false
	}
	_, _, _ = s.KV.Delete(ctx, tenantPK(g.Tenant), skHeldNotice(g.ID, hand))
	return true
}

// sendViewPage is a held send's view: the page held still, as frames, and
// under it what its request would send, read from the paused request now,
// with Don't send and Send it. Scrolling is its only input.
func (s *Server) sendViewPage(w http.ResponseWriter, r *http.Request, g *Grant, rec *signInRecord) {
	lang, l := speech(r, g)
	v, why, err := s.heldView(r.Context(), rec)
	if err != nil {
		s.endSend(r.Context(), g, rec, handExpired, why)
		s.page(w, lang, http.StatusGone, l.NotSent, notSentWords(l, rec, why))
		return
	}
	type shown struct{ Name, Value string }
	show := func(fs []browser.HeldField) []shown {
		out := make([]shown, 0, len(fs))
		for _, f := range fs {
			val := f.Value
			if f.Masked {
				val = l.SendMasked(f.Length, f.Last4)
			}
			out = append(out, shown{Name: f.Name, Value: val})
		}
		return out
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src blob:; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = sendTmpl.Execute(w, map[string]any{"Waits": codeSendWaits, "Lang": lang, "Dir": words.Dir(lang), "Title": l.SendTitle(v.To), "Note": l.SendNote, "L": l,
		"Where": v.Method + " " + v.Origin + v.Path, "Fields": show(v.Fields), "Query": show(v.Query), "Digest": v.Digest})
}

// browserViewSend is the view's own Send it: POST /browser/view/{token}/send,
// body {digest}, the digest the view was drawn with.
func (s *Server) browserViewSend(w http.ResponseWriter, r *http.Request) {
	viewHeaders(w)
	g, _, rec, why := s.viewOf(r, r.PathValue("token"))
	if why != "" {
		writeErr(w, http.StatusNotFound, why)
		return
	}
	var req struct {
		Digest string `json:"digest"`
	}
	body, err := readBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := decodeStrict(body, &req); err != nil || req.Digest == "" || len(req.Digest) > 128 {
		writeErr(w, http.StatusBadRequest, "the body is {digest}, the one the view showed")
		return
	}
	s.answerSend(w, r, g, rec, req.Digest)
}

// browserViewDontSend is the view's Don't send: the held send is failed,
// nothing is sent, and the taf reads declined.
func (s *Server) browserViewDontSend(w http.ResponseWriter, r *http.Request) {
	viewHeaders(w)
	g, _, rec, why := s.viewOf(r, r.PathValue("token"))
	if why != "" {
		writeErr(w, http.StatusNotFound, why)
		return
	}
	if rec.Kind != kindSend {
		writeErr(w, http.StatusConflict, "this hand-over isn't a held send")
		return
	}
	s.endSend(r.Context(), g, rec, handDeclined, "")
	_, l := speech(r, g)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "title": l.NotSent, "words": l.NotSentDeclined})
}

// sendTmpl is a held send's view. Its words are planque's; the fields are
// the request's own data, shown as data.
var sendTmpl = template.Must(template.New("send").Parse(`<!doctype html><html lang="{{.Lang}}" dir="{{.Dir}}"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Title}}</title>
<style>
body{margin:0;font:15px system-ui,sans-serif;background:#111;color:#eee}
h1{font-size:17px;margin:0;padding:10px 8px 4px}
.bar{display:flex;gap:6px;padding:8px;flex-wrap:wrap;align-items:center;background:#222}
button{padding:10px 14px;font:inherit;border:0;border-radius:6px;background:#555;color:#fff}
#send{background:#06c}
#frame{display:block;width:100%;height:auto;background:#000}
#note,#where{padding:4px 8px;color:#bbb;font-size:13px;margin:0}
#where{font-family:ui-monospace,monospace;word-break:break-all}
h2{font-size:15px;margin:8px 8px 4px}
dl{margin:0 8px;display:grid;grid-template-columns:auto 1fr;gap:4px 10px}
dt,dd{margin:0;font-family:ui-monospace,monospace;word-break:break-all}
dt{color:#9bd}
</style></head><body>
<h1 id="title">{{.Title}}</h1>
<p id="note">{{.Note}}</p>
<img id="frame" alt="{{.L.FrameAlt}}">
<div class="bar"><button id="up">▲</button><button id="down">▼</button></div>
<h2>{{.L.SendFields}}</h2>
<p id="where" dir="ltr">{{.Where}}</p>
<dl dir="ltr">{{range .Fields}}<dt>{{.Name}}</dt><dd>{{.Value}}</dd>{{end}}{{range .Query}}<dt>?{{.Name}}</dt><dd>{{.Value}}</dd>{{end}}</dl>
<div class="bar"><button id="dont">{{.L.DontSend}}</button><button id="send" data-digest="{{.Digest}}">{{.L.SendIt}}</button></div>
<script>
(() => {
  const base = location.pathname.replace(/\/$/, '');
  const img = document.getElementById('frame'), note = document.getElementById('note'), title = document.getElementById('title');
  const size = () => ({w: img.naturalWidth || 1280, h: img.naturalHeight || 900});
  let busy = false, stopped = false;
  const post = (path, body) => fetch(base + path, {method: 'POST', headers: body ? {'Content-Type': 'application/json'} : {}, body: body ? JSON.stringify(body) : undefined});
  const end = (j) => { stopped = true; if (j.title) title.textContent = j.title; note.textContent = j.words || j.error || ''; for (const b of document.querySelectorAll('button')) b.disabled = true; };
  async function frame() {
    if (busy || stopped) return;
    busy = true;
    try {
      const r = await post('/frame');
      if (r.status === 404) { end(await r.json().catch(() => ({}))); return; }
      if (r.ok) { const b = await r.blob(); const u = URL.createObjectURL(b); img.onload = () => URL.revokeObjectURL(u); img.src = u; }
    } catch (e) {} finally { busy = false; }
  }
  setInterval(frame, 900); frame();
  const scroll = dy => post('/input', {kind: 'scroll', x: Math.round(size().w / 2), y: Math.round(size().h / 2), delta_y: dy}).then(() => setTimeout(frame, 250));
  document.getElementById('up').onclick = () => scroll(-400);
  document.getElementById('down').onclick = () => scroll(400);
  document.getElementById('dont').onclick = async () => { const r = await post('/dont-send'); end(await r.json().catch(() => ({}))); };
  // One tap is the whole yes: while another task is on the site, the view asks again by itself.
  document.getElementById('send').onclick = async (e) => {
    const send = e.target;
    send.disabled = true;
    while (!stopped) {
      let j;
      try { j = await (await post('/send', {digest: send.dataset.digest})).json(); } catch (err) { j = {}; }
      if (stopped) return;
      if (j.code !== {{.Waits}}) { end(j); return; }
      note.textContent = j.words;
      await new Promise((go) => setTimeout(go, j.retry_after * 1000));
    }
  };
})();
</script></body></html>`))

// noteSendLetGo writes on the call that held rec's send that its person's Send lets it go, before it goes.
func (s *Server) noteSendLetGo(ctx context.Context, g *Grant, rec *signInRecord) error {
	return s.markSendLetGo(ctx, g, rec, true)
}

// noteNothingWent takes the mark back where the worker's own answer to the release says nothing went (lapsed, a mismatch, or
// gone), so its end can be written. Where that can't be written, the record keeps the mark, and it reads unknown.
func (s *Server) noteNothingWent(ctx context.Context, g *Grant, rec *signInRecord) {
	if err := s.markSendLetGo(context.WithoutCancel(ctx), g, rec, false); err != nil {
		s.log().WarnContext(ctx, "a held send that didn't go keeps its call let go: it reads unknown", slog.String("grant", g.ID), logerr.Err(err))
	}
}

// markSendLetGo sets SendLetGo on the call that held rec's send.
func (s *Server) markSendLetGo(ctx context.Context, g *Grant, rec *signInRecord, letGo bool) error {
	var h chromeHand
	if _, err := getDoc(ctx, s.KV, pkHostedHand(g.ID, rec.Hand), "-", &h); err != nil {
		return err
	}
	if h.Op == "" || h.Grant != g.ID || h.Tenant != g.Tenant {
		return errors.New("the hand-over names no call of this connection's")
	}
	var op operation
	it, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skOp(g.ID, h.Op), &op)
	if err != nil {
		return err
	}
	op.SendLetGo = letGo
	return putDoc(ctx, s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: it.TTL, Lease: it.Lease}, op, store.Cond{Ver: &it.Ver})
}
