package planque

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/store"
)

// Watching a run (Coach step 4b): the owner sees, on the phone, the page a
// taf's run is on in the hosted browser, as a picture of the end of its latest
// step, with the step it was. View only: no input, unlike the sign-in and
// hand-over views.
//
// No picture is ever stored. The worker keeps the latest step's covered
// picture in its own memory, per session (browser.Watcher), and drops it when
// the session closes at the call's end. planque's table holds only which
// session the grant's call is in and the step's words, for watchTTL, deleted
// at the call's end and the grant's end: the instance that runs a call isn't
// the one that answers the phone, and the table's backups would keep a
// picture for weeks. The phone's poll resumes the session and asks the worker
// for that picture. Never on a page that takes a payment. The owner's own
// Chrome isn't watched here: the run's tab is in their own window.

const (
	// watchTTL is how long a call's watch item lives if the call's end never
	// deletes it.
	watchTTL = 60 * time.Second
	// watchViewTTL is how long a watch view's link works.
	watchViewTTL = 15 * time.Minute
	// watchMaxBytes is the most a watch's picture weighs.
	watchMaxBytes = 300 << 10
)

func pkWatch(grant string) string     { return "WATCH#" + grant }
func pkWatchToken(sha string) string  { return "WATCHTOKEN#" + sha }
func pkWatchView(grant string) string { return "WATCHVIEW#" + grant }

// watchView is the grant's one watch link: its token's hash. A second ask
// replaces it, and the first link answers ended.
type watchView struct {
	TokenSHA256 string `json:"token_sha256"`
}

// watchItem is the grant's running call as its watch may see it: the
// session to ask for the picture, and the step's words. Never a picture.
type watchItem struct {
	Run     string    `json:"run,omitempty"`
	Session string    `json:"session"`
	Step    string    `json:"step"`
	Held    string    `json:"held,omitempty"`
	At      time.Time `json:"at"`
}

type watchToken struct {
	Tenant  string    `json:"tenant"`
	Grant   string    `json:"grant"`
	Expires time.Time `json:"expires"`
}

// noteWatch has the worker keep the covered picture of the page a hosted
// run's step ended on, and notes the session and step for the owner's watch,
// while Watch is on and the grant has a live watch link: a run nobody watches
// is never pictured. A page that takes a payment is never pictured, nor any
// page while the account's AI consent doesn't cover pictures (read from tafs
// for the grant's own account, at each step). Best effort: nothing here
// changes the call.
func (s *Server) noteWatch(ctx context.Context, g *Grant, run string, sess browser.Session, page browser.Page, step string) {
	if !s.Watch || chromeSess(sess) {
		return
	}
	wt, ok := sess.(browser.Watcher)
	if !ok {
		return
	}
	// A worker before covered pictures (contract 5) answers none: nothing to watch.
	if _, n := s.workerState(ctx); n < browser.PictureContract {
		return
	}
	var view watchView
	if vit, err := getDoc(ctx, s.KV, pkWatchView(g.ID), "-", &view); err != nil || vit.TTL < s.now().Unix() {
		return
	}
	item := watchItem{Run: run, Session: sess.ID(), Step: step, At: s.now()}
	switch {
	case browser.Payment(page):
		// The worker refuses a payment page too; planque doesn't even ask.
		item.Held = "look_payment"
	case !s.Pictures.Yes(ctx, g.Tenant):
		item.Held = CodeLookNotConsented
	default:
		if _, _, err := wt.Covered(ctx, "", watchMaxBytes); err != nil {
			return
		}
	}
	it := store.Item{PK: pkWatch(g.ID), SK: "-", Ver: 1, TTL: s.now().Add(watchTTL).Unix()}
	if err := putDoc(ctx, s.KV, it, item, store.Cond{}); err != nil {
		s.log().WarnContext(ctx, "the watch wasn't noted", slog.String("grant", g.ID))
	}
}

// endWatch forgets the grant's watch item: at a call's end and the grant's.
func (s *Server) endWatch(ctx context.Context, g *Grant) {
	if s.Watch {
		_, _, _ = s.KV.Delete(ctx, pkWatch(g.ID), "-")
	}
}

// watchStep is a step as the watch names it: its place in the call and the
// page's address as an answer gives it.
func watchStep(i, of int, page browser.Page) string {
	where := browser.MaskURL(page.URL)
	if where == "" {
		where = browser.Site(page.URL)
	}
	return fmt.Sprintf("step %d of %d: %s", i, of, where)
}

// startWatch is the phone's signed ask to watch a browser grant's runs:
// POST …/grants/{id}/watch. It answers a one-time link to the watch, good for
// watchViewTTL; a second ask makes the first link useless.
func (s *Server) startWatch(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	if !s.Watch {
		writeErr(w, http.StatusNotFound, "watching a run isn't offered here")
		return
	}
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	if g.Request.Kind != KindBrowser || g.Request.Browser == nil || g.Request.Browser.Driver != "" {
		writeErr(w, http.StatusConflict, "only a run in the hosted browser can be watched here")
		return
	}
	if s.hostedPaused(r.Context(), g.Tenant) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "planque's hosted browser is paused for now: no watch was opened", "code": CodeBrowserPaused})
		return
	}
	// A watch is pictures of pages: only with the account's yes for them, as browse_look asks.
	if !s.Pictures.Yes(r.Context(), g.Tenant) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the account's AI consent doesn't cover pictures now: no watch was opened", "code": CodeLookNotConsented})
		return
	}
	token := rand.Text()
	expires := s.now().Add(watchViewTTL)
	ttl := expires.Add(time.Minute).Unix()
	var cur watchView
	vit, err := getDoc(r.Context(), s.KV, pkWatchView(g.ID), "-", &cur)
	cond := store.Cond{NotExists: true}
	ver := int64(1)
	if err == nil {
		cond = store.Cond{Ver: &vit.Ver}
		ver = vit.Ver + 1
	} else if !errors.Is(err, errNotFound) {
		s.fail(w, r, err)
		return
	}
	old := cur.TokenSHA256
	cur.TokenSHA256 = tokenHash(token)
	if err := putDoc(r.Context(), s.KV, store.Item{PK: pkWatchView(g.ID), SK: "-", Ver: ver, TTL: ttl}, cur, cond); err != nil {
		s.fail(w, r, err)
		return
	}
	it := store.Item{PK: pkWatchToken(cur.TokenSHA256), SK: "-", Ver: 1, TTL: ttl}
	if err := putDoc(r.Context(), s.KV, it, watchToken{Tenant: g.Tenant, Grant: g.ID, Expires: expires}, store.Cond{NotExists: true}); err != nil {
		s.fail(w, r, err)
		return
	}
	if old != "" {
		_, _, _ = s.KV.Delete(r.Context(), pkWatchToken(old), "-")
	}
	g.event(s.now(), "the watch of its runs was opened "+sr.approval.Who())
	_ = s.saveGrant(r.Context(), g)
	writeJSON(w, http.StatusOK, map[string]any{"watch": s.BaseURL + "/browser/watch/" + token, "expires": expires.UTC().Format(time.RFC3339)})
}

// watchNow answers the watch's poll: GET /browser/watch/{token}/frame. The
// latest step's picture, from the worker's memory (image/jpeg, the step in
// Watch-Step), or JSON: {held, step} when the step's picture was withheld,
// {idle} when no call is running, {ended} when the link is no longer good.
func (s *Server) watchNow(w http.ResponseWriter, r *http.Request) {
	viewHeaders(w)
	sha := tokenHash(r.PathValue("token"))
	var tok watchToken
	if _, err := getDoc(r.Context(), s.KV, pkWatchToken(sha), "-", &tok); err != nil || !s.now().Before(tok.Expires) {
		writeJSON(w, http.StatusNotFound, map[string]any{"ended": true})
		return
	}
	// Only the grant's latest link: a second ask ended this one.
	var cur watchView
	if _, err := getDoc(r.Context(), s.KV, pkWatchView(tok.Grant), "-", &cur); err != nil || cur.TokenSHA256 != sha {
		writeJSON(w, http.StatusNotFound, map[string]any{"ended": true})
		return
	}
	g, err := s.loadGrant(r.Context(), tok.Tenant, tok.Grant)
	if err != nil || g.Status != StatusConnected {
		writeJSON(w, http.StatusNotFound, map[string]any{"ended": true})
		return
	}
	// KIFF's switch paused the hosted browser: the watch ends with it.
	if s.hostedPaused(r.Context(), g.Tenant) {
		writeJSON(w, http.StatusNotFound, map[string]any{"ended": true, "code": CodeBrowserPaused})
		return
	}
	var item watchItem
	it, err := getDoc(r.Context(), s.KV, pkWatch(g.ID), "-", &item)
	// The table may keep an expired item a while: its time is checked here.
	if err != nil || it.TTL < s.now().Unix() || item.Session == "" {
		writeJSON(w, http.StatusOK, map[string]any{"idle": true})
		return
	}
	held := func(why string) {
		writeJSON(w, http.StatusOK, map[string]any{"held": why, "step": item.Step, "at": item.At.UTC().Format(time.RFC3339)})
	}
	// Asked again at each poll: a yes withdrawn since stops the pictures at once, a kept one included.
	if !s.Pictures.Yes(r.Context(), g.Tenant) {
		held(CodeLookNotConsented)
		return
	}
	if item.Held != "" {
		held(item.Held)
		return
	}
	resumer, ok := s.Browser.(browser.Resumer)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"idle": true})
		return
	}
	sess, err := resumer.Resume(r.Context(), item.Session)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"idle": true})
		return
	}
	wt, ok := sess.(browser.Watcher)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"idle": true})
		return
	}
	last, ok, err := wt.LastCovered(r.Context())
	switch {
	case err != nil || !ok:
		writeJSON(w, http.StatusOK, map[string]any{"idle": true})
	case last.Why != "" || len(last.JPEG) == 0:
		held(last.Why)
	case len(last.JPEG) > watchMaxBytes:
		// The session's last covered picture is another tool's (browse_look's, up to 1 MB), not a step's: never
		// served past the watch's size.
		held("look_too_big")
	default:
		jpeg := last.JPEG
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Watch-Step", base64.StdEncoding.EncodeToString([]byte(item.Step)))
		w.Header().Set("Watch-At", item.At.UTC().Format(time.RFC3339))
		_, _ = w.Write(jpeg)
	}
}
