package planque

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// Kept pictures of a taf's steps in the owner's Chrome (chrome_screenshot.go)
// are a choice made per Chrome, by the person who paired it, and any of the
// account's managers can turn them off for every Chrome, which deletes those
// kept (the owner's split, 14 Dec: the look on by default, the kept record a
// per-person opt-in). A picture is kept only when every gate holds: the
// account's AI consent, the grant's pictures sentence, this choice, and no
// managers' off; so no one else's yes keeps a picture in someone's Chrome,
// and no one's withdrawal is undone by another's.

// capAccountSettings is what KIFF calls changing an account-wide setting
// planque keeps, such as turning off pictures (KIFF's verifiable
// capabilities, given to the account's admins): the managers' off needs it.
const capAccountSettings = "account.settings"

// skChromePicturesOff holds the managers' off for the account's Chromes.
const skChromePicturesOff = "CHROMEPICTURESOFF"

// chromePicturesOffDoc is the managers' off: on, and who turned it on, when.
type chromePicturesOffDoc struct {
	Off bool      `json:"off"`
	By  string    `json:"by"`
	At  time.Time `json:"at"`
}

// chromePicturesOff is whether a manager turned kept pictures off for every
// Chrome on the account. A read that fails says off: no picture is kept on a
// guess.
func (s *Server) chromePicturesOff(ctx context.Context, tenant string) bool {
	var d chromePicturesOffDoc
	if _, err := getDoc(ctx, s.KV, tenantPK(tenant), skChromePicturesOff, &d); err != nil {
		return !errors.Is(err, errNotFound)
	}
	return d.Off
}

// chromeKeepsPictures is whether pictures of a taf's steps may be kept in
// the named Chrome now: the person who paired it turned them on, and no
// manager turned them off for the account. A read that fails says no.
func (s *Server) chromeKeepsPictures(ctx context.Context, tenant, chrome string) bool {
	var c Chrome
	if _, err := getDoc(ctx, s.KV, tenantPK(tenant), skChrome(chrome), &c); err != nil {
		return false
	}
	return c.KeepPictures && c.PairedBy != "" && !s.chromePicturesOff(ctx, tenant)
}

// setChromePictures is the person who paired a Chrome turning its kept
// pictures on or off (PUT …/chromes/{chrome}/pictures, {"keep": bool}). Only
// they may: anyone else is refused, and a Chrome paired before its pairer
// was kept is paired again first. Turning them off deletes the ones kept.
func (s *Server) setChromePictures(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	if s.chromeOffFor(w, sr.tenant) {
		return
	}
	id := r.PathValue("chrome")
	if !chromeIDRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "no such Chrome")
		return
	}
	var req struct {
		Keep *bool `json:"keep"`
	}
	if err := decodeStrict(sr.body, &req); err != nil || req.Keep == nil {
		writeErr(w, http.StatusBadRequest, `want {"keep": true or false}`)
		return
	}
	var c Chrome
	item, err := getDoc(r.Context(), s.KV, tenantPK(sr.tenant), skChrome(id), &c)
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such Chrome")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if c.PairedBy == "" {
		writeErr(w, http.StatusConflict, "this Chrome was paired before its pictures were a choice: pair it again to choose")
		return
	}
	if sr.approval.Subject == "" || sr.approval.Subject != c.PairedBy {
		writeErr(w, http.StatusForbidden, "only the person who paired this Chrome chooses whether pictures are kept in it")
		return
	}
	if *req.Keep && s.chromePicturesOff(r.Context(), sr.tenant) {
		writeErr(w, http.StatusConflict, "a manager turned kept pictures off for this account's Chromes")
		return
	}
	c.KeepPictures = *req.Keep
	ver := item.Ver
	if err := putDoc(r.Context(), s.KV, item, c, store.Cond{Ver: &ver}); err != nil {
		s.fail(w, r, err)
		return
	}
	if !c.KeepPictures {
		_ = s.dropChromeShots(r.Context(), sr.tenant, shotsOf{Chrome: id})
	}
	s.log().InfoContext(r.Context(), "chrome pictures chosen", slog.String("tenant", sr.tenant), slog.String("chrome", id), slog.Bool("keep", c.KeepPictures))
	writeJSON(w, http.StatusOK, map[string]any{"chrome_id": id, "keep_pictures": c.KeepPictures})
}

// setChromePicturesOff is a manager turning kept pictures off, or back on,
// for every Chrome on the account (PUT …/chromes/pictures, {"off": bool}).
// Off deletes every Chrome's kept pictures at once; back on, only Chromes
// whose pairer chose to keep them keep any, from then on.
func (s *Server) setChromePicturesOff(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	if s.chromeOffFor(w, sr.tenant) {
		return
	}
	var req struct {
		Off *bool `json:"off"`
	}
	if err := decodeStrict(sr.body, &req); err != nil || req.Off == nil {
		writeErr(w, http.StatusBadRequest, `want {"off": true or false}`)
		return
	}
	d := chromePicturesOffDoc{Off: *req.Off, By: sr.approval.Subject, At: s.now().UTC()}
	if err := putDoc(r.Context(), s.KV, store.Item{PK: tenantPK(sr.tenant), SK: skChromePicturesOff}, d, store.Cond{}); err != nil {
		s.fail(w, r, err)
		return
	}
	left := false
	if d.Off {
		if err := s.dropChromeShots(r.Context(), sr.tenant, shotsOf{AllChromes: true}); err != nil {
			left = true
			s.log().WarnContext(r.Context(), "chrome pictures off: some left for the sweep", slog.String("tenant", sr.tenant), logerr.Err(err))
		}
	}
	s.log().InfoContext(r.Context(), "chrome pictures off set", slog.String("tenant", sr.tenant), slog.Bool("off", d.Off))
	writeJSON(w, http.StatusOK, map[string]any{"pictures_off": d.Off, "deleting": left})
}
