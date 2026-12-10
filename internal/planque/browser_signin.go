package planque

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// The live sign-in view (kiff/planque#86, step 4): the owner signs in to
// a site themselves, on their phone, in a view of the grant's own browser
// that planque serves. The phone asks for the view with a signed request;
// planque starts a session on the worker with the grant's kept sign-ins
// and answers a one-time URL the app opens. The page shows the browser
// as frames and sends the owner's taps, typing and keys to it; nothing
// of the page is read for an agent, and no frame is kept. When the owner
// taps Done, the session's cookies are sealed as the grant's sign-in. A
// view not finished in ten minutes lapses, and nothing is kept from it.
// While a view is open, the taf's calls on the grant are refused. A view
// that reaches a page that takes a payment keeps nothing, and no card is
// typed in any view (owner_pays.go).

// signInViewTTL is how long a sign-in view is good for.
const signInViewTTL = 10 * time.Minute

// CodeSigningIn: a call refused while the owner's sign-in view is open.
const CodeSigningIn = "signing_in"

// The sign-in view's start refuses with a code and words a person reads
// ({error, code, words}), so the app shows planque's line, never only its own.
const (
	CodeNoSuchGrant     = "no_such_grant"    // no connection by that id on this account
	CodeNotABrowser     = "not_a_browser"    // a connection that isn't a browser's
	CodeNotConnected    = "not_connected"    // a browser connection that isn't connected now
	CodeViewUnsupported = "view_unsupported" // this installation's browser can't hold a view
)

// urlRefusedWords is the line a person reads for a start URL browser.Allowed
// refused, by its code: each says what was wrong with that page.
func urlRefusedWords(code string) string {
	switch code {
	case browser.CodeSiteNotListed:
		return "That page isn't on this connection's sites, so no sign-in was opened there."
	case browser.CodeBadURL:
		return "That address can't be opened: it must be a secure (https) page on one of this connection's sites."
	case browser.CodeAddressPrivate:
		return "The browser opens sites by their name, never an address or a local name, so no sign-in was opened there."
	}
	return "That page can't be opened for a sign-in, so none was opened."
}

// signInRefused answers the view's start with a refusal the person reads.
func signInRefused(w http.ResponseWriter, status int, code, why, words string) {
	writeJSON(w, status, map[string]string{"error": why, "code": code, "words": words})
}

// signInRecord is an open sign-in view, on the grant.
type signInRecord struct {
	TokenSHA256 string    `json:"token_sha256"`
	Session     string    `json:"session"`
	Site        string    `json:"site,omitempty"`
	Expires     time.Time `json:"expires"`
	OpenedAt    time.Time `json:"opened_at"`
	// SiteAt is when planque sent the session to Site: before the view's
	// first page, or the hand-over's open (closeHosted's record of it).
	SiteAt time.Time `json:"site_at,omitzero"`
	// Lease is the account's browser session the view holds
	// (browser_lease.go), freed when the view ends.
	Lease *browserLease `json:"lease,omitempty"`
	// Hand is the hosted hand-over this view was opened for by the taf
	// (hosted_hand.go), with the taf's words; empty for the owner's own
	// sign-in view. Its view has no token until the phone asks for it.
	Hand  string `json:"hand,omitempty"`
	Words string `json:"words,omitempty"`
	// From is the version of the sealed sign-ins the session opened with. A
	// hand-over's Done seals over that version only, never over a newer one;
	// the owner's own view seals over a newer sign-in, never over a wipe
	// newer than it (keepViewState).
	From int64 `json:"from,omitempty"`
	// Paid: the owner's own view reached a page that takes a payment
	// (owner_pays.go). The grant's sealed sign-ins were deleted then, and
	// Done seals nothing from this view.
	Paid bool `json:"paid,omitempty"`
	// Kind is kindSend for a held send's hand-over (send_hand.go): Hold is
	// the worker's hold and Send what it is. Its view takes scrolling only,
	// has no Done, and keeps no sign-in.
	Kind string    `json:"kind,omitempty"`
	Hold string    `json:"hold,omitempty"`
	Send *handSend `json:"send,omitempty"`
	// Answering: one answer to the held send (Send it, Don't send, Not now,
	// a page that pays) took it, by a conditional write (claimSend); any
	// other finds it taken and does nothing.
	Answering bool `json:"answering,omitempty"`
}

// signInToken is the view's token, hashed, pointing at its grant.
type signInToken struct {
	Tenant  string    `json:"tenant"`
	Grant   string    `json:"grant"`
	Expires time.Time `json:"expires"`
}

func skBrowserSignIn(id string) string { return "BROWSER_SIGNIN#" + id }
func pkSignInToken(hash string) string { return "BROWSERVIEW#" + hash }

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// openSignIn is the grant's open sign-in view, or nil.
func (s *Server) openSignIn(ctx context.Context, g *Grant) (*signInRecord, error) {
	var rec signInRecord
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skBrowserSignIn(g.ID), &rec); errors.Is(err, errNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if !s.now().Before(rec.Expires) {
		return nil, nil
	}
	return &rec, nil
}

// sent is the site the view or hand-over opened, as planque's record of
// the hosts it sent the session to (closeHosted): the requests that
// followed reached it through the owner's own inputs, which name no page
// planque saw.
func (rec *signInRecord) sent() browser.Pace {
	if rec.Site == "" || rec.SiteAt.IsZero() {
		return nil
	}
	return browser.Pace{browser.PaceKey("https://" + rec.Site): rec.SiteAt.UnixMilli()}
}

// dropSignIn forgets an open view and ends its session, best effort.
func (s *Server) dropSignIn(ctx context.Context, g *Grant) {
	var rec signInRecord
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skBrowserSignIn(g.ID), &rec); err != nil {
		return
	}
	if r, ok := s.Browser.(browser.Resumer); ok && rec.Session != "" {
		if sess, err := r.Resume(ctx, rec.Session); err == nil {
			_, _ = s.closeHosted(ctx, sess, rec.Lease, rec.sent())
		}
	}
	_, _, _ = s.KV.Delete(ctx, tenantPK(g.Tenant), skBrowserSignIn(g.ID))
	_, _, _ = s.KV.Delete(ctx, pkSignInToken(rec.TokenSHA256), "-")
	s.dropBrowserLease(context.WithoutCancel(ctx), rec.Lease)
}

// startBrowserSignIn is the phone's signed ask for a sign-in view on a
// browser grant: POST …/grants/{id}/sign-in, body {url?}. It answers the
// view's URL, good for ten minutes, which the app opens. A view still
// open on the grant is ended first.
func (s *Server) startBrowserSignIn(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	var req struct {
		URL string `json:"url"`
	}
	if len(sr.body) > 0 {
		if err := decodeStrict(sr.body, &req); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		signInRefused(w, http.StatusNotFound, CodeNoSuchGrant, "no such grant",
			"This connection isn't on your account any more. Open the taf's Setup again.")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if g.Request.Kind != KindBrowser {
		signInRefused(w, http.StatusConflict, CodeNotABrowser, "this connection has no browser to sign in with",
			"This connection doesn't use a browser, so there's no site to sign in to here.")
		return
	}
	if g.Status != StatusConnected {
		signInRefused(w, http.StatusConflict, CodeNotConnected, "this connection is "+g.Status+"; it takes no sign-in now",
			"This connection isn't connected right now, so it can't open a sign-in. Connect it again first.")
		return
	}
	if why := grantSitesRefusal(g); why != "" {
		signInRefused(w, http.StatusConflict, CodeSitesUnsafe, why,
			"This connection's sites can't be used safely, so no sign-in was opened. Ask Coach to set them again.")
		return
	}
	if s.Browser != nil && !s.browserOnFor(g.Tenant) {
		signInRefused(w, http.StatusConflict, CodeBrowserOff, "planque's hosted browser isn't offered to this account",
			"Websites aren't available on your account, so no sign-in was opened.")
		return
	}
	if s.hostedPaused(r.Context(), g.Tenant) {
		signInRefused(w, http.StatusServiceUnavailable, CodeBrowserPaused, "planque's hosted browser is paused for now: no view was opened",
			"Websites are paused for now, so no sign-in was opened. Try again later.")
		return
	}
	resumer, ok := s.Browser.(browser.Resumer)
	if s.Browser == nil || !ok {
		signInRefused(w, http.StatusServiceUnavailable, CodeViewUnsupported, "this installation's browser can't hold a sign-in view",
			"This installation can't show a live sign-in view, so none was opened.")
		return
	}
	open, err := s.openSignIn(r.Context(), g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A new ask from the phone replaces a view still open (one the owner
	// closed in the app before Done, say): the old one ends, keeping
	// nothing, so a view closed by mistake never locks the owner, or the
	// taf's calls, out until it lapses.
	if open != nil {
		s.dropSignIn(r.Context(), g)
		g.event(s.now(), "the open sign-in view was ended for a new one; nothing was kept from it")
	}
	sites := []string(nil)
	if g.Request.Browser != nil {
		sites = g.Request.Browser.Sites
	}
	start := strings.TrimSpace(req.URL)
	if start == "" && len(sites) > 0 {
		start = "https://" + sites[0] + "/"
	}
	if start != "" {
		if code, why := browser.Allowed(start, sites); code != "" {
			signInRefused(w, http.StatusBadRequest, code, "url: "+why, urlRefusedWords(code))
			return
		}
	}
	state, from, err := s.openBrowserState(r.Context(), g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The view is the account's browser session while it's open, as a taf's
	// call is: one at a time, so it waits for none and none waits for it.
	lease, left, err := s.takeBrowserLease(r.Context(), g.Tenant, s.now().Add(signInViewTTL))
	if errors.Is(err, errBrowserBusy) {
		secs := max(int(left.Round(time.Second)/time.Second), 1)
		busy := fmt.Sprintf("A taf is using this connection's browser right now. Try again in about %d seconds.", secs)
		writeJSON(w, http.StatusConflict, map[string]any{"error": busy, "code": browser.CodeBrowserBusy, "words": busy, "retry_after": secs})
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	sess, err := s.startHosted(r.Context(), resumer.(browser.Worker), lease, browser.Start{Grant: g.ID, State: state, Sites: sites})
	if errors.Is(err, browser.ErrWorkerBusy) {
		// Between sessions (each worker task serves one): a wait, said as
		// the busy lease above is, never as the browser being down.
		s.dropBrowserLease(context.WithoutCancel(r.Context()), lease)
		secs := max(int(workerBusyWait/time.Second), 1)
		busy := fmt.Sprintf("The browser is getting a fresh session ready. Try again in about %d seconds.", secs)
		s.log().WarnContext(r.Context(), "browser busy", slog.String("grant", g.ID), slog.String("tool", "sign_in_view"), slog.Int("retry_after", secs))
		writeJSON(w, http.StatusConflict, map[string]any{"error": busy, "code": browser.CodeBrowserBusy, "words": busy, "retry_after": secs})
		return
	}
	if err != nil {
		s.dropBrowserLease(context.WithoutCancel(r.Context()), lease)
		s.log().WarnContext(r.Context(), "sign-in view not started", slog.String("grant", g.ID), logerr.Err(err))
		writeErr(w, http.StatusServiceUnavailable, "the browser couldn't be started: "+err.Error())
		return
	}
	siteAt := time.Now()
	if start != "" {
		if err := sess.Input(r.Context(), browser.Input{Kind: "go", URL: start}); err != nil {
			_, _ = s.closeHosted(r.Context(), sess, lease, nil)
			s.dropBrowserLease(context.WithoutCancel(r.Context()), lease)
			writeErr(w, http.StatusBadGateway, "the page couldn't be opened: "+err.Error())
			return
		}
	}
	token := rand.Text()
	now := s.now()
	rec := signInRecord{TokenSHA256: tokenHash(token), Session: sess.ID(), Site: browser.Site(start), Expires: now.Add(signInViewTTL), OpenedAt: now.UTC(), SiteAt: siteAt.UTC(), Lease: lease, From: from}
	ttl := rec.Expires.Add(time.Minute).Unix()
	if err := putDoc(r.Context(), s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skBrowserSignIn(g.ID), Ver: 1, TTL: ttl}, rec, store.Cond{}); err != nil {
		_, _ = s.closeHosted(r.Context(), sess, lease, nil)
		s.dropBrowserLease(context.WithoutCancel(r.Context()), lease)
		s.fail(w, r, err)
		return
	}
	if err := putDoc(r.Context(), s.KV, store.Item{PK: pkSignInToken(rec.TokenSHA256), SK: "-", Ver: 1, TTL: ttl}, signInToken{Tenant: g.Tenant, Grant: g.ID, Expires: rec.Expires}, store.Cond{NotExists: true}); err != nil {
		_, _ = s.closeHosted(r.Context(), sess, lease, nil)
		s.dropBrowserLease(context.WithoutCancel(r.Context()), lease)
		s.fail(w, r, err)
		return
	}
	g.event(now, "a sign-in view was opened "+sr.approval.Who())
	keepLang(r, g)
	_ = s.saveGrant(r.Context(), g)
	writeJSON(w, http.StatusOK, map[string]any{"view": s.BaseURL + "/browser/view/" + token, "expires": rec.Expires.UTC().Format(time.RFC3339),
		"words": "Sign in to the site yourself in the view. Nothing you type is seen by the taf. Tap Done when you're signed in."})
}

// viewOf is the open view a token names: its grant and session. why is
// the refusal in words when there is none, in the language of r's view:
// its grant's, once known, else the browser's.
func (s *Server) viewOf(r *http.Request, token string) (g *Grant, sess browser.Session, rec *signInRecord, why string) {
	ctx := r.Context()
	_, l := speech(r, nil)
	if token == "" || len(token) > 128 {
		return nil, nil, nil, l.ViewUnknown
	}
	var t signInToken
	if _, err := getDoc(ctx, s.KV, pkSignInToken(tokenHash(token)), "-", &t); err != nil {
		return nil, nil, nil, l.ViewGone
	}
	if !s.now().Before(t.Expires) {
		return nil, nil, nil, l.ViewLapsed(int(signInViewTTL.Minutes()))
	}
	g, err := s.loadGrant(ctx, t.Tenant, t.Grant)
	if err != nil {
		return nil, nil, nil, l.ViewConnectionGone
	}
	_, l = speech(r, g)
	open, err := s.openSignIn(ctx, g)
	if err != nil || open == nil || open.TokenSHA256 != tokenHash(token) {
		return nil, nil, nil, l.ViewFinished
	}
	// Paused by KIFF's switch: the view ends here, its session closed and
	// nothing kept, before anything is typed into or read from it.
	if s.hostedPaused(ctx, g.Tenant) {
		s.dropSignIn(ctx, g)
		return nil, nil, nil, l.ViewBrowserEnded
	}
	resumer, ok := s.Browser.(browser.Resumer)
	if !ok || !s.browserOnFor(g.Tenant) {
		return nil, nil, nil, l.ViewNoBrowser
	}
	sess, err = resumer.Resume(ctx, open.Session)
	if err != nil {
		return nil, nil, nil, l.ViewBrowserEnded
	}
	return g, sess, open, ""
}

// viewHeaders keep the view and its frames out of caches and referrers.
func viewHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
}

// browserView serves the view page.
func (s *Server) browserView(w http.ResponseWriter, r *http.Request) {
	viewHeaders(w)
	token := r.PathValue("token")
	g, _, rec, why := s.viewOf(r, token)
	if why != "" {
		lang, l := speech(r, g)
		s.page(w, lang, http.StatusNotFound, l.SignInView, why)
		return
	}
	if rec.Kind == kindSend {
		s.sendViewPage(w, r, g, rec)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src blob:; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	lang, l := speech(r, g)
	minutes := int(signInViewTTL.Minutes())
	title, note, hint := l.ViewTitleAny, l.ViewNoteAny(minutes), "https://…"
	if rec.Site != "" {
		title, note, hint = l.ViewTitle(rec.Site), l.ViewNote(rec.Site, minutes), "https://"+rec.Site+"/…"
	}
	// A hand-over shows the taf's own words, as the extension does: the
	// step is the taf's to name, and the person's to do.
	// The site is planque's, from the page; the words are the taf's, shown
	// in quotes as its words (a page the taf read can steer them).
	if rec.Hand != "" {
		title, note = rec.Site, "“"+rec.Words+"”"
	}
	_ = viewTmpl.Execute(w, map[string]any{"Lang": lang, "Title": title, "Note": note, "URLHint": hint, "L": l})
}

// browserViewFrame is the browser as shown now, JPEG. Never kept.
func (s *Server) browserViewFrame(w http.ResponseWriter, r *http.Request) {
	viewHeaders(w)
	g, sess, rec, why := s.viewOf(r, r.PathValue("token"))
	if why != "" {
		writeErr(w, http.StatusNotFound, why)
		return
	}
	if why, ended := s.handOnPaymentPage(r.Context(), g, sess, rec); ended {
		writeErr(w, http.StatusNotFound, why)
		return
	}
	// The owner's own view on a page that takes a payment: the grant's
	// sealed sign-ins go now, and Done will keep nothing (owner_pays.go).
	if rec.Hand == "" && !rec.Paid {
		if page, ok := livePage(r.Context(), sess); ok && browser.Payment(page) {
			if s.ownerViewPays(r.Context(), g, rec, browser.Site(page.URL)) {
				writeErr(w, http.StatusNotFound, s.whyViewEnded(r.Context(), g))
				return
			}
		}
	}
	jpeg, err := sess.Frame(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, "no frame: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(jpeg)
}

// browserViewInput is the owner's act: a tap, text, a key, a scroll, or
// going to a URL, which must be on the grant's sites.
func (s *Server) browserViewInput(w http.ResponseWriter, r *http.Request) {
	viewHeaders(w)
	g, sess, rec, why := s.viewOf(r, r.PathValue("token"))
	if why != "" {
		writeErr(w, http.StatusNotFound, why)
		return
	}
	// A step handed over: nothing reaches a page that pays.
	if why, ended := s.handOnPaymentPage(r.Context(), g, sess, rec); ended {
		writeErr(w, http.StatusNotFound, why)
		return
	} else if why != "" {
		writeErr(w, http.StatusConflict, why)
		return
	}
	var in browser.Input
	body, err := readBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := decodeStrict(body, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := in.Check(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// A held send's view takes scrolling only, here on the server, whatever
	// the page sends: no tap, text, key or address reaches the page.
	if rec.Kind == kindSend && in.Kind != "scroll" {
		writeErr(w, http.StatusConflict, "a send held for you takes scrolling only: nothing reaches the page")
		return
	}
	// A card is never typed through planque (owner_pays.go): a card number
	// on any page, and anything on a page that takes a payment, stops here.
	// The owner's own view on such a page also forgets the grant's sign-ins.
	// A card number in a URL is typed into the browser and sent to the site
	// as surely as typed text is.
	if in.Kind == "go" && cardInURL(in.URL) {
		writeErr(w, http.StatusConflict, whyCardTyped)
		return
	}
	if in.Kind == "type" || rec.Hand == "" {
		page, read := livePage(r.Context(), sess)
		// The owner's own view sends nothing to a page it can't read: a tap
		// there could place an order unseen, and the view not forget it.
		if rec.Hand == "" && !read {
			writeErr(w, http.StatusConflict, whyPageUnread)
			return
		}
		if rec.Hand == "" && browser.Payment(page) {
			if s.ownerViewPays(r.Context(), g, rec, browser.Site(page.URL)) {
				writeErr(w, http.StatusNotFound, s.whyViewEnded(r.Context(), g))
				return
			}
		}
		if in.Kind == "type" {
			if why := typedRefusal(page, read, in.Text); why != "" {
				writeErr(w, http.StatusConflict, why)
				return
			}
		}
	}
	if in.Kind == "go" {
		sites := []string(nil)
		if g.Request.Browser != nil {
			sites = g.Request.Browser.Sites
		}
		if code, why := browser.Allowed(in.URL, sites); code != "" {
			writeErr(w, http.StatusBadRequest, why)
			return
		}
	}
	if err := sess.Input(r.Context(), in); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	// Text typed into a page that turned into a payment page as it landed
	// (an in-page step adding card fields) ends the hand-over at once.
	if in.Kind == "type" {
		if why, ended := s.handOnPaymentPage(r.Context(), g, sess, rec); ended {
			writeErr(w, http.StatusNotFound, why)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// browserViewDone ends the view: the session's cookies become the
// grant's sealed sign-in, the view is forgotten, and the grant's record
// says so.
func (s *Server) browserViewDone(w http.ResponseWriter, r *http.Request) {
	viewHeaders(w)
	g, sess, rec, why := s.viewOf(r, r.PathValue("token"))
	if why != "" {
		writeErr(w, http.StatusNotFound, why)
		return
	}
	// A held send's view has no Done, and keeps no sign-in.
	if rec.Kind == kindSend {
		writeErr(w, http.StatusConflict, "a send held for you has no Done: send it, or don't")
		return
	}
	// Done on a page that pays seals nothing: the hand-over ends put off.
	if why, ended := s.handOnPaymentPage(r.Context(), g, sess, rec); ended {
		writeErr(w, http.StatusNotFound, why)
		return
	}
	// The owner's own view that reached a page that takes a payment, now or
	// before, keeps nothing (owner_pays.go).
	paid, site, unchecked := rec.Paid, rec.Site, false
	if rec.Hand == "" {
		if page, ok := livePage(r.Context(), sess); ok {
			site = browser.Site(page.URL)
			paid = paid || browser.Payment(page)
		} else {
			// A page it can't read may be anything: the view keeps nothing.
			unchecked = true
		}
	}
	state, err := s.closeHosted(r.Context(), sess, rec.Lease, rec.sent())
	_, _, _ = s.KV.Delete(r.Context(), tenantPK(g.Tenant), skBrowserSignIn(g.ID))
	_, _, _ = s.KV.Delete(r.Context(), pkSignInToken(rec.TokenSHA256), "-")
	s.dropBrowserLease(context.WithoutCancel(r.Context()), rec.Lease)
	if rec.Hand == "" && paid {
		words, said := paidDoneWords, "the owner's view at "+site+" was closed after a page that takes a payment; nothing the site kept was sealed, so the connection's next session starts signed out"
		// The payment page already deleted them and recorded it (rec.Paid is
		// written only after ownerViewPays' delete succeeded): once is enough.
		// A payment seen only now, at Done, deletes them here.
		if !rec.Paid {
			if forgot, held := s.forgetSignIns(r.Context(), g, site); !forgot {
				words, said = paidStillThereWords, "the owner's view at "+site+" was closed after a page that takes a payment; nothing from it was sealed, but the connection's saved sign-in couldn't be deleted"
				if held {
					words, said = paidNotForgotWords, said+"; its next session deletes it first, or doesn't start"
				}
			}
		}
		g.event(s.now(), said)
		_ = s.saveGrant(r.Context(), g)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "words": words})
		return
	}
	if rec.Hand == "" && unchecked {
		g.event(s.now(), "the owner's view was closed on a page planque couldn't check; nothing from it was sealed")
		_ = s.saveGrant(r.Context(), g)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "words": uncheckedDoneWords})
		return
	}
	_, l := speech(r, g)
	if err != nil {
		s.log().WarnContext(r.Context(), "a sign-in view's browser didn't hand its sign-in back", slog.String("grant", g.ID), logerr.Err(err))
		writeErr(w, http.StatusBadGateway, l.NotHandedBack)
		return
	}
	if rec.Hand != "" {
		s.keepBrowserState(r.Context(), g, state, &rec.From)
		_ = s.answerHandAt(r.Context(), pkHostedHand(g.ID, rec.Hand), handDone, nil)
		g.event(s.now(), "the person did the step handed to them at "+rec.Site+" on the phone; what the site kept is sealed for the taf's calls")
		_ = s.saveGrant(r.Context(), g)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "words": l.DoneWords})
		return
	}
	if kept, err := s.keepViewState(r.Context(), g, state, rec.From); err == nil && !kept {
		// Disconnected (or its sign-ins deleted) while the view was open:
		// nothing of it is sealed for a grant that no longer holds any.
		g.event(s.now(), "the owner's view was closed after the connection's sign-ins were deleted; nothing from it was sealed")
		_ = s.saveGrant(r.Context(), g)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "words": wipedDoneWords})
		return
	} else if err != nil {
		s.log().WarnContext(r.Context(), "the owner's view's sign-in not kept", slog.String("grant", g.ID), logerr.Err(err))
		writeErr(w, http.StatusBadGateway, l.NotHandedBack)
		return
	}
	what := "the sign-in view was closed; what the site kept is sealed for the taf's calls"
	if rec.Site != "" {
		what = "signed in at " + rec.Site + " on the phone; what the site kept is sealed for the taf's calls"
	}
	g.event(s.now(), what)
	_ = s.saveGrant(r.Context(), g)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "words": l.DoneWords})
}

// viewTmpl is the view: the browser as frames, the owner's input sent
// back. Its words are planque's; the app only opens the URL.
var viewTmpl = template.Must(template.New("view").Parse(`<!doctype html><html lang="{{.Lang}}"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Title}}</title>
<style>
body{margin:0;font:15px system-ui,sans-serif;background:#111;color:#eee}
.bar{display:flex;gap:6px;padding:8px;flex-wrap:wrap;align-items:center;background:#222}
.bar input{flex:1;min-width:120px;padding:8px;font:inherit;border:1px solid #555;border-radius:6px;background:#000;color:#eee}
button{padding:8px 12px;font:inherit;border:0;border-radius:6px;background:#3a6;color:#fff}
button.k{background:#555}
#done{background:#06c}
#frame{display:block;width:100%;height:auto;background:#000;touch-action:manipulation}
#note{padding:8px;color:#bbb;font-size:13px}
</style></head><body>
<div class="bar"><input id="url" placeholder="{{.URLHint}}" autocapitalize="off" autocorrect="off"><button id="go">{{.L.Go}}</button></div>
<img id="frame" alt="{{.L.FrameAlt}}">
<div class="bar"><input id="text" placeholder="{{.L.TypeHere}}" autocapitalize="off" autocorrect="off"><button id="send">{{.L.Send}}</button>
<button class="k" data-key="Enter">{{.L.Enter}}</button><button class="k" data-key="Backspace">⌫</button><button class="k" data-key="Tab">{{.L.Tab}}</button>
<button class="k" id="up">▲</button><button class="k" id="down">▼</button><button id="done">{{.L.Done}}</button></div>
<p id="note">{{.Note}}</p>
<script>
(() => {
  const base = location.pathname.replace(/\/$/, '');
  const img = document.getElementById('frame'), note = document.getElementById('note');
  // A tap is mapped by the last frame's own size, whatever the browser's
  // window or scale: the frame is the browser's pixels.
  const size = () => ({w: img.naturalWidth || 1280, h: img.naturalHeight || 900});
  let busy = false, stopped = false, lastY = 450;
  const say = t => { note.textContent = t; };
  const post = (path, body) => fetch(base + path, {method: 'POST', headers: body ? {'Content-Type': 'application/json'} : {}, body: body ? JSON.stringify(body) : undefined});
  const input = async (body) => {
    const r = await post('/input', body);
    if (!r.ok) { const e = await r.json().catch(() => ({})); say(e.error || {{.L.DidntWork}}); }
    setTimeout(frame, 250);
  };
  async function frame() {
    if (busy || stopped) return;
    busy = true;
    try {
      const r = await post('/frame');
      if (r.status === 404) { stopped = true; say((await r.json()).error); return; }
      if (r.ok) { const b = await r.blob(); const u = URL.createObjectURL(b); img.onload = () => URL.revokeObjectURL(u); img.src = u; }
    } catch (e) {} finally { busy = false; }
  }
  setInterval(frame, 900); frame();
  img.addEventListener('click', e => {
    const r = img.getBoundingClientRect(), s = size();
    const x = Math.round((e.clientX - r.left) * s.w / r.width), y = Math.round((e.clientY - r.top) * s.h / r.height);
    lastY = y; input({kind: 'tap', x, y});
  });
  document.getElementById('go').onclick = () => { const u = document.getElementById('url').value.trim(); if (u) input({kind: 'go', url: u}); };
  document.getElementById('send').onclick = () => { const t = document.getElementById('text'); if (t.value) { input({kind: 'type', text: t.value}); t.value = ''; } };
  for (const b of document.querySelectorAll('button[data-key]')) b.onclick = () => input({kind: 'key', key: b.dataset.key});
  document.getElementById('up').onclick = () => input({kind: 'scroll', x: Math.round(size().w / 2), y: lastY, delta_y: -400});
  document.getElementById('down').onclick = () => input({kind: 'scroll', x: Math.round(size().w / 2), y: lastY, delta_y: 400});
  document.getElementById('done').onclick = async () => {
    stopped = true;
    const r = await post('/done'); const j = await r.json().catch(() => ({}));
    say(j.words || j.error || {{.L.Done}});
    for (const b of document.querySelectorAll('button')) b.disabled = true;
  };
})();
</script></body></html>`))
