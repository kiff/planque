package planque

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/stepkey"
	"github.com/kiff/planque/internal/store"
)

// browse_look in the owner's Chrome: a picture of the run's page for the
// model, as the hosted browser's (look.go), taken by the extension with
// every password field and every other site's frame covered, and no picture
// at all where tafs' vectors/page-look.json says to stop.
//
//   - planque asks for one only on a grant the owner approved with the
//     pictures sentence (signedShots) and browser.look, while PLANQUE_LOOK
//     and PLANQUE_CHROME_SCREENSHOTS are on, the account's AI consent covers
//     pictures, and the build the Chrome runs answers a look (its builds
//     line marks "look"); never on a sensitive site, whatever build answers.
//   - Sending the step records a one-time allowance for that step and that
//     Chrome. The extension uploads the picture against it (postChromeLook),
//     signed with its own key under its own label, then answers the step
//     with the picture's SHA-256 and the tab's address.
//   - planque hands the picture to the model only when the signed answer
//     names its hash and the address is the page the call read, then
//     deletes it. Every other way the call ends deletes it too, and one never
//     asked for lapses after chromeLookAfter. What's kept is the hash, under
//     its step and the account, for 30 days (the privacy page's line).

const (
	labelLook = "tafs-chrome/look/v1"
	// chromeLookAfter is how long after a look step's expiry its picture may
	// still come, and how long an uploaded picture waits to be taken.
	chromeLookAfter = 2 * time.Minute
	// chromeLookKept is how long a picture's hash is kept under its step.
	chromeLookKept = 30 * 24 * time.Hour
	// chromeLooksPerAddress bounds uploads per address in chromePostWindow.
	chromeLooksPerAddress = 300
)

// pkChromeLookAllowed is the allowance a look step's sending records.
func pkChromeLookAllowed(chrome, step string) string {
	return "CHROMELOOKOK#" + chrome + "#" + step
}

// pkChromeLookPicture is an uploaded picture, sealed, until the call takes it.
func pkChromeLookPicture(chrome, step string) string {
	return "CHROMELOOKPIC#" + chrome + "#" + step
}

// skChromeLook is a picture's kept hash, under the account.
func skChromeLook(step string) string { return "CHROMELOOK#" + step }

type chromeLookAllowed struct {
	Tenant string `json:"tenant"`
	Grant  string `json:"grant"`
	Run    string `json:"run"`
}

type chromeLookPicture struct {
	SHA256 string `json:"sha256"`
	Sealed []byte `json:"sealed"`
}

// chromeLookHash is what's kept of a picture the model was given.
type chromeLookHash struct {
	Step   string    `json:"step"`
	Chrome string    `json:"chrome"`
	Grant  string    `json:"grant"`
	Run    string    `json:"run"`
	SHA256 string    `json:"sha256"`
	At     time.Time `json:"at"`
}

// sha256Hex is a SHA-256 in lower-case hex, as a look's answer names its picture.
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func chromeLookBinding(tenant, step string) map[string]string {
	return map[string]string{"tenant": tenant, "kind": "chrome_look", "step": step}
}

// chromeLookAnswer is a look step's signed answer: why there's no picture,
// or the picture's hash and the address it was taken on.
type chromeLookAnswer struct {
	Why    string
	SHA256 string
	URL    string
}

// chromeLookRefusal says why browse_look isn't run on g, a grant in the
// owner's Chrome, now: "" when it may be.
func (s *Server) chromeLookRefusal(ctx context.Context, g *Grant) (string, string) {
	b := g.Request.Browser
	switch {
	case !s.Look || !s.ChromeScreenshots:
		return CodeLookOff, "pictures of pages aren't offered now: read the page with browse_read"
	case b == nil || !b.Look || !signedShots(g):
		return CodeLookNotConsented, "this connection wasn't approved with pictures of pages: read the page with browse_read"
	case !s.Pictures.Yes(ctx, g.Tenant):
		// Read from tafs at each look: a yes withdrawn after approval stops
		// the next picture.
		return CodeLookNotConsented, "the account's AI consent doesn't cover pictures now: read the page with browse_read"
	case !s.chromeTakesLook(ctx, g.Tenant, b.Chrome):
		return CodeLookOff, "the owner's Chrome runs a build that takes no pictures of pages: read the page with browse_read"
	}
	return "", ""
}

// chromeTakesLook is whether the paired Chrome's running build answers a look.
func (s *Server) chromeTakesLook(ctx context.Context, tenant, chrome string) bool {
	var c Chrome
	if chrome == "" {
		return false
	}
	if _, err := getDoc(ctx, s.KV, tenantPK(tenant), skChrome(chrome), &c); err != nil {
		return false
	}
	return s.buildTakesLook(c)
}

// allowChromeLook records that step, a look planque is sending, may have a
// picture uploaded, once, until the step lapses plus chromeLookAfter. The
// step isn't sent without it.
func (s *Server) allowChromeLook(ctx context.Context, tenant string, step chromeStep) error {
	ttl := time.UnixMilli(step.Exp).Add(chromeLookAfter).Unix() + 1
	return putDoc(ctx, s.KV, store.Item{PK: pkChromeLookAllowed(step.ChromeID, step.ID), SK: "-", TTL: ttl},
		chromeLookAllowed{Tenant: tenant, Grant: step.Grant, Run: step.Run}, store.Cond{NotExists: true})
}

// dropChromeLook deletes whatever is left of a look step: its picture and
// its allowance, so a picture that comes late is refused.
func (s *Server) dropChromeLook(ctx context.Context, chrome, step string) {
	_, _, _ = s.KV.Delete(ctx, pkChromeLookPicture(chrome, step), "-")
	_, _, _ = s.KV.Delete(ctx, pkChromeLookAllowed(chrome, step), "-")
}

// look sends a look step on the run's tab, for ref's element or the whole
// view, and waits for the Chrome's signed answer. The step's id comes back
// with it, whatever the answer, for the picture to be taken or dropped.
func (c *chromeSession) look(ctx context.Context, ref string) (chromeLookAnswer, string, error) {
	p, err := c.stepPage(ctx, chromeStep{Op: "look", Ref: ref})
	step := chromeStepID(c.run, c.n)
	if err != nil {
		return chromeLookAnswer{}, step, err
	}
	if p.Look == nil {
		return chromeLookAnswer{}, step, &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the Chrome's answer to a look didn't say whether it took a picture"}
	}
	return *p.Look, step, nil
}

// readChromeLook is a look step's signed answer: its page field holds
// {look: ""|why, sha256, url}; a refusal is read as any step's.
func readChromeLook(body map[string]json.RawMessage) (chromePage, error) {
	var ok bool
	_ = json.Unmarshal(body["ok"], &ok)
	if !ok {
		return readChromeResult(body)
	}
	var pg struct {
		Look   *string `json:"look"`
		SHA256 string  `json:"sha256"`
		URL    string  `json:"url"`
	}
	if json.Unmarshal(body["page"], &pg) != nil || pg.Look == nil {
		return chromePage{}, &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the Chrome's answer to a look didn't say whether it took a picture"}
	}
	if *pg.Look != "" {
		why := *pg.Look
		// The Chrome's own words never reach the taf: a reason off the list
		// reads as the covers not being trusted.
		if _, known := lookWhy[why]; !known {
			why = browser.LookUncovered
		}
		return chromePage{Look: &chromeLookAnswer{Why: why}}, nil
	}
	if !sha256Hex.MatchString(pg.SHA256) || pg.URL == "" {
		return chromePage{}, &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the Chrome's answer to a look named no picture"}
	}
	return chromePage{Page: browser.Page{URL: pg.URL}, Look: &chromeLookAnswer{SHA256: pg.SHA256, URL: pg.URL}}, nil
}

// chromeLook runs browse_look in the owner's Chrome on the page the call
// read, and answers the picture as an image beside its site and address, or
// why there's none. Nothing of the picture outlives the call but its hash.
func (s *Server) chromeLook(ctx context.Context, g *Grant, sess *chromeSession, page browser.Page, ref string) (string, map[string]any) {
	u, err := url.Parse(page.URL)
	if err != nil || browser.SensitiveHost(u.Hostname()) {
		// Never asked of a sensitive site, whatever build would answer.
		return OpNotSent, browserRefusal(browser.LookSensitive, lookWhy[browser.LookSensitive], false)
	}
	if ref != "" && !browser.LookRef.MatchString(ref) {
		return OpNotSent, browserRefusal(CodeBadArguments, "ref is a field, control or link of the latest read, such as f12, c3 or l7", false)
	}
	ans, step, err := sess.look(ctx, ref)
	defer s.dropChromeLook(context.WithoutCancel(ctx), sess.chrome, step)
	switch {
	case err != nil:
		return OpNotSent, chromeFailed(err, 0)
	case ans.Why != "":
		return OpNotSent, browserRefusal(ans.Why, lookWhy[ans.Why], false)
	case !samePlace(ans.URL, page.URL):
		// The tab moved between the call's read and the picture.
		return OpNotSent, browserRefusal(browser.CodePageChanged, "the page moved before its picture was taken: read it again", false)
	}
	img, ok := s.takeChromeLook(ctx, g.Tenant, sess.chrome, step, ans.SHA256)
	if !ok {
		return OpNotSent, browserRefusal(browser.CodeBrowserDown, "the owner's Chrome's picture of the page didn't arrive: read the page with browse_read", false)
	}
	now := s.now().UTC()
	kept := chromeLookHash{Step: step, Chrome: sess.chrome, Grant: g.ID, Run: sess.run, SHA256: ans.SHA256, At: now}
	_ = putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skChromeLook(step), TTL: now.Add(chromeLookKept).Unix()}, kept, store.Cond{})
	v := map[string]any{"site": browser.Site(page.URL), "url": answerURL(page.URL), "picture": "image/webp", "covered": "password fields and other sites' frames; no picture is taken while a card or code field is shown"}
	r := browserAnswer(v)
	// The text first, as every answer has it; the picture after it.
	r["content"] = append(r["content"].([]map[string]string), map[string]string{"type": "image", "data": base64.StdEncoding.EncodeToString(img), "mimeType": "image/webp"})
	return OpDone, r
}

// samePlace is whether two addresses are one page: the same origin and path.
func samePlace(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && ua.Scheme == ub.Scheme && ua.Host == ub.Host && ua.EscapedPath() == ub.EscapedPath()
}

// takeChromeLook is step's uploaded picture, opened, when its hash is the one
// the signed answer names; it's deleted either way.
func (s *Server) takeChromeLook(ctx context.Context, tenant, chrome, step, sum string) ([]byte, bool) {
	var pic chromeLookPicture
	if _, err := getDoc(ctx, s.KV, pkChromeLookPicture(chrome, step), "-", &pic); err != nil {
		return nil, false
	}
	_, _, _ = s.KV.Delete(ctx, pkChromeLookPicture(chrome, step), "-")
	if pic.SHA256 != sum {
		return nil, false
	}
	img, err := s.Sealer.Open(ctx, pic.Sealed, chromeLookBinding(tenant, step))
	if err != nil {
		return nil, false
	}
	got := sha256.Sum256(img)
	if hex.EncodeToString(got[:]) != sum {
		return nil, false
	}
	return img, true
}

// postChromeLook is POST /v1/extension/steps/{step}/look: the extension's
// picture for a look step planque sent it, signed with its key over
// {chrome_id, step, sha256} under labelLook. It's taken once, only against
// the step's allowance for that Chrome, and held sealed until the call takes
// it, at most chromeLookAfter.
func (s *Server) postChromeLook(w http.ResponseWriter, r *http.Request) {
	if !s.Look || !s.ChromeScreenshots || s.chromeOff(w) {
		if !s.Look || !s.ChromeScreenshots {
			writeErr(w, http.StatusNotFound, "pictures of pages aren't taken here")
		}
		return
	}
	if !s.chromeCounted(r, "look#"+chromeAddress(r), chromePostWindow, chromeLooksPerAddress) {
		s.chromeTooMany(w)
		return
	}
	step := r.PathValue("step")
	raw, err := io.ReadAll(io.LimitReader(r.Body, chromeShotBody+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "the body is unreadable")
		return
	}
	if len(raw) > chromeShotBody {
		writeErr(w, http.StatusRequestEntityTooLarge, "the picture is over 120 KB: nothing was taken")
		return
	}
	var in struct {
		ChromeID string `json:"chrome_id"`
		Image    string `json:"image"`
		Sig      string `json:"sig"`
	}
	if step == "" || json.Unmarshal(raw, &in) != nil || !chromeIDRe.MatchString(in.ChromeID) || in.Image == "" || in.Sig == "" {
		writeErr(w, http.StatusBadRequest, "send {chrome_id, image, sig}: the Chrome's id, the WebP picture in base64url, and its key's signature over {chrome_id, step, sha256}")
		return
	}
	img, err := base64.RawURLEncoding.DecodeString(in.Image)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "image is the WebP bytes in base64url, unpadded")
		return
	}
	if len(img) > chromeShotMax {
		writeErr(w, http.StatusRequestEntityTooLarge, "the picture is over 120 KB: nothing was taken")
		return
	}
	if width, height, ok := webpSize(img); !ok || width < 1 || width > chromeShotWidth || height < 1 || height > chromeShotHeight {
		writeErr(w, http.StatusUnsupportedMediaType, "the picture is a WebP image at most 1280 pixels wide and 8000 high: nothing was taken")
		return
	}
	sum := sha256.Sum256(img)
	digest := hex.EncodeToString(sum[:])
	gone := func() { writeErr(w, http.StatusNotFound, "no step of this Chrome takes a picture") }
	var ok chromeLookAllowed
	if _, err := getDoc(r.Context(), s.KV, pkChromeLookAllowed(in.ChromeID, step), "-", &ok); err != nil || ok.Tenant == "" {
		gone()
		return
	}
	var c Chrome
	if _, err := getDoc(r.Context(), s.KV, tenantPK(ok.Tenant), skChrome(in.ChromeID), &c); err != nil {
		gone()
		return
	}
	if !stepkey.Verify(c.Key, labelLook, map[string]string{"chrome_id": in.ChromeID, "step": step, "sha256": digest}, in.Sig) {
		gone()
		return
	}
	// Once: the allowance goes as the picture is taken.
	if _, found, err := s.KV.Delete(r.Context(), pkChromeLookAllowed(in.ChromeID, step), "-"); err != nil {
		s.fail(w, r, err)
		return
	} else if !found {
		gone()
		return
	}
	sealed, err := s.Sealer.Seal(r.Context(), img, chromeLookBinding(ok.Tenant, step))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	item := store.Item{PK: pkChromeLookPicture(in.ChromeID, step), SK: "-", TTL: s.now().Add(chromeLookAfter).Unix() + 1}
	if err := putDoc(r.Context(), s.KV, item, chromeLookPicture{SHA256: digest, Sealed: sealed}, store.Cond{NotExists: true}); err != nil {
		if errors.Is(err, store.ErrCondition) {
			gone()
			return
		}
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
