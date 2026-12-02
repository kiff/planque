package planque

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kiff/planque/internal/appconfig"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// picked is the app's reviewed way of reaching only the files the owner
// picked, frozen in the grant's approval, or nil for an app that has none.
func picked(g *Grant) *appconfig.Picked {
	if g == nil || g.Request.Application == nil {
		return nil
	}
	return g.Request.Application.Definition.Picked
}

// pickedRefusal says why a call of an app that reaches only picked files
// can't be sent, or "": the call must name, by the picked argument, one of
// the files the owner picked and signed. A grant with none picked sends
// nothing. Checked before the request is built, so nothing reaches the
// vendor for a file the owner didn't pick, whatever the scope would allow.
func pickedRefusal(g *Grant, args map[string]any) string {
	p := picked(g)
	if p == nil {
		return ""
	}
	if len(g.Picked) == 0 {
		return "the owner picked no file for this connection yet"
	}
	id, _ := args[p.Argument].(string)
	if id == "" {
		return p.Argument + " must name one of the files the owner picked"
	}
	if !slices.ContainsFunc(g.Picked, func(f PickedFile) bool { return f.ID == id }) {
		return p.Argument + " " + id + " isn't one of the files the owner picked"
	}
	return ""
}

// pickedID is a vendor's file id as a picker gives it: letters, digits,
// hyphens and underscores, nothing that could leave its place in a path.
var pickedID = regexp.MustCompile(`^[A-Za-z0-9_-]{10,200}$`)

// pickedTitle is a file's title made safe to show and sign: one line,
// without controls or direction marks, at most 200 characters.
func pickedTitle(title string) string {
	title = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u200b' || r == '\ufeff':
			return -1
		}
		return r
	}, title)
	title = strings.Join(strings.Fields(title), " ")
	if r := []rune(title); len(r) > 200 {
		title = string(r[:200])
	}
	return title
}

// pkPick is a pick under way's one-time key, by its SHA-256: the picker
// page's only way to its grant. It goes once the files are kept, or lapses.
func pkPick(hash string) string { return "PICK#" + hash }

type pendingPick struct {
	Tenant  string    `json:"tenant"`
	Grant   string    `json:"grant"`
	Expires time.Time `json:"expires"`
}

// pickChangeTTL is how long a change of the picked files may take, from the
// owner's signed ask to the page sending the files.
const pickChangeTTL = 30 * time.Minute

// startPicking opens a pick for g until by: a new one-time key whose hash
// the grant and the page's way to it keep, never the key. It replaces any
// pick under way. The caller saves g.
func (s *Server) startPicking(ctx context.Context, g *Grant, change bool, by time.Time) (string, error) {
	if old := g.Picking; old != nil && old.KeyHash != "" {
		_, _, _ = s.KV.Delete(ctx, pkPick(old.KeyHash), "-")
	}
	key := oauth.Random(24)
	h := tokenHash(key)
	if err := putDoc(ctx, s.KV, store.Item{PK: pkPick(h), SK: "-", TTL: by.Unix()}, pendingPick{Tenant: g.Tenant, Grant: g.ID, Expires: by}, store.Cond{NotExists: true}); err != nil {
		return "", err
	}
	g.Picking = &Picking{KeyHash: h, By: by.UTC(), Change: change}
	return key, nil
}

// pickURL is the picker page for a key: the key in the fragment, so it
// never reaches a log, a referrer or planque's own access lines.
func (s *Server) pickURL(key string) string { return s.BaseURL + "/oauth/pick#k=" + key }

// samePicked reports whether ids are exactly the files of a pick, in any
// order, each once.
func samePicked(files []PickedFile, ids []string) bool {
	if len(ids) != len(files) {
		return false
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] || !slices.ContainsFunc(files, func(f PickedFile) bool { return f.ID == id }) {
			return false
		}
		seen[id] = true
	}
	return true
}

// pickedFileIDs are a pick's ids, in its order.
func pickedFileIDs(files []PickedFile) []string {
	ids := make([]string, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	return ids
}

// readPickedTitle reads one picked file's title at the vendor, with the
// grant's own token, by the app's reviewed title read: a file the token
// can't open (not picked through this app, or another kind) isn't kept.
func (s *Server) readPickedTitle(ctx context.Context, g *Grant, p *appconfig.Picked, access, id string) (string, error) {
	target := strings.TrimSuffix(g.Request.Application.Definition.Server, "/") + strings.Replace(p.TitleRead, "{"+p.Argument+"}", id, 1)
	if hostOf(target) != hostOf(g.Request.Application.Definition.Server) {
		return "", errors.New("the title read would leave the app's server")
	}
	ans, err := s.REST.CallAs(ctx, "GET", target, "", nil, openapi.Auth{In: "header", Name: "Authorization", Prefix: "Bearer "}, access)
	if err != nil {
		return "", errors.New("the vendor couldn't be reached")
	}
	if ans.Status != http.StatusOK || ans.Cut {
		return "", fmt.Errorf("the vendor answered %d", ans.Status)
	}
	var doc any
	if json.Unmarshal(ans.Body, &doc) != nil {
		return "", errors.New("the vendor's answer isn't JSON")
	}
	for _, part := range strings.Split(p.TitleField, ".") {
		m, ok := doc.(map[string]any)
		if !ok {
			return "", errors.New("the vendor's answer has no title")
		}
		doc = m[part]
	}
	title, _ := doc.(string)
	if title = pickedTitle(title); title == "" {
		return "", errors.New("the vendor's answer has no title")
	}
	return title, nil
}

//go:embed pick.html
var pickHTML string

var pickTmpl = template.Must(template.New("pick").Parse(pickHTML))

// pickPage is the picker page: the vendor's own picker, which offers the
// app's file types only, and sends the ids picked to planque with the key
// in the page's fragment. It holds nothing of the grant: without the key it
// can't send anything, and what it sends planque checks with the vendor.
func (s *Server) pickPage(w http.ResponseWriter, r *http.Request) {
	lang, l := speech(r, nil)
	if s.Picker.APIKey == "" || s.Picker.AppID == "" {
		s.page(w, lang, http.StatusServiceUnavailable, l.PickTitle, l.PickUnavailable)
		return
	}
	nonce := oauth.Random(16)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"' https://apis.google.com https://accounts.google.com/gsi/client; "+
		"style-src 'unsafe-inline' https://accounts.google.com/gsi/style; frame-src https://docs.google.com https://accounts.google.com; "+
		"connect-src 'self' https://accounts.google.com/gsi/; img-src https://ssl.gstatic.com https://*.googleusercontent.com; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)
	_ = pickTmpl.Execute(w, map[string]any{"Lang": lang, "Nonce": nonce, "L": l, "APIKey": s.Picker.APIKey, "AppID": s.Picker.AppID})
}

// pickAsk is what the picker page sends: its key and the ids picked.
type pickAsk struct {
	Key string   `json:"key"`
	IDs []string `json:"ids,omitempty"`
}

// pickAnswer tells the page what to say, and, for a sign-in's pick, the
// link back to the app with the confirm code: as the sign-in's own return.
type pickAnswer struct {
	Message string `json:"message"`
	Link    string `json:"link,omitempty"`
	Again   bool   `json:"again,omitempty"`
	// Config for the picker, for the key's grant only.
	ClientID  string   `json:"client_id,omitempty"`
	Scope     string   `json:"scope,omitempty"`
	MimeTypes []string `json:"mime_types,omitempty"`
	Max       int      `json:"max,omitempty"`
	Title     string   `json:"title,omitempty"`
}

// pickFor is the grant a pick key opens, or an answer saying why none: a
// key planque never gave, spent or lapsed opens nothing.
func (s *Server) pickFor(ctx context.Context, key string, l words.Lines) (*Grant, *appconfig.Picked, string, *pickAnswer, error) {
	if key == "" || len(key) > 200 {
		return nil, nil, "", &pickAnswer{Message: l.PickUnknown}, nil
	}
	h := tokenHash(key)
	var p pendingPick
	if _, err := getDoc(ctx, s.KV, pkPick(h), "-", &p); errors.Is(err, errNotFound) {
		return nil, nil, "", &pickAnswer{Message: l.PickUnknown}, nil
	} else if err != nil {
		return nil, nil, "", nil, err
	}
	if s.now().After(p.Expires) {
		return nil, nil, "", &pickAnswer{Message: l.PickUnknown}, nil
	}
	g, err := s.loadGrant(ctx, p.Tenant, p.Grant)
	if errors.Is(err, errNotFound) {
		return nil, nil, "", &pickAnswer{Message: l.PickUnknown}, nil
	}
	if err != nil {
		return nil, nil, "", nil, err
	}
	pk := picked(g)
	k := g.Picking
	wantStatus := StatusSignedIn
	if k != nil && k.Change {
		wantStatus = StatusConnected
	}
	if pk == nil || k == nil || k.KeyHash != h || s.now().After(k.By) || g.Status != wantStatus {
		return nil, nil, "", &pickAnswer{Message: l.PickUnknown}, nil
	}
	return g, pk, h, nil, nil
}

// pickConfig answers the page the picker's settings for its key: the app's
// client, its file types and how many may be picked. Nothing is changed.
func (s *Server) pickConfig(w http.ResponseWriter, r *http.Request) {
	_, l := speech(r, nil)
	var ask pickAsk
	if err := decodeStrict(readSmall(r), &ask); err != nil || ask.IDs != nil {
		writeJSON(w, http.StatusBadRequest, pickAnswer{Message: l.PickUnknown})
		return
	}
	g, p, _, refused, err := s.pickFor(r.Context(), ask.Key, l)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if refused != nil {
		writeJSON(w, http.StatusNotFound, refused)
		return
	}
	_, gl := speech(r, g)
	writeJSON(w, http.StatusOK, pickAnswer{Message: gl.PickNote(p.Max), ClientID: g.Request.Application.ClientID,
		Scope:     strings.Join(g.Request.Application.Definition.OAuth.Scopes, " "),
		MimeTypes: p.MimeTypes, Max: p.Max, Title: gl.PickTitleFor(vendorName(g))})
}

// pickPost keeps the files the page sends for a pick under way, once the
// vendor has read each one's title with the grant's own token. For a
// sign-in, it answers the link back to the app with the confirm code, which
// the approving device signs with the files' ids; for a change, the files
// wait for the owner's device to sign them (setPicked).
func (s *Server) pickPost(w http.ResponseWriter, r *http.Request) {
	_, l := speech(r, nil)
	var ask pickAsk
	if err := decodeStrict(readSmall(r), &ask); err != nil {
		writeJSON(w, http.StatusBadRequest, pickAnswer{Message: l.PickUnknown})
		return
	}
	g, p, h, refused, err := s.pickFor(r.Context(), ask.Key, l)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if refused != nil {
		writeJSON(w, http.StatusNotFound, refused)
		return
	}
	lang, gl := speech(r, g)
	_ = lang
	if len(ask.IDs) == 0 {
		writeJSON(w, http.StatusBadRequest, pickAnswer{Message: gl.PickNone, Again: true})
		return
	}
	if len(ask.IDs) > p.Max {
		writeJSON(w, http.StatusBadRequest, pickAnswer{Message: gl.PickTooMany(p.Max), Again: true})
		return
	}
	seen := map[string]bool{}
	for _, id := range ask.IDs {
		if !pickedID.MatchString(id) || seen[id] {
			writeJSON(w, http.StatusBadRequest, pickAnswer{Message: gl.PickNotOpened, Again: true})
			return
		}
		seen[id] = true
	}
	access, _, err := s.accessToken(r.Context(), g, 0)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, pickAnswer{Message: gl.PickNotOpened, Again: true})
		return
	}
	files := make([]PickedFile, 0, len(ask.IDs))
	for _, id := range ask.IDs {
		title, err := s.readPickedTitle(r.Context(), g, p, access, id)
		if err != nil {
			g.event(s.now(), "a picked file wasn't kept: "+vendorName(g)+" didn't open it for this connection ("+err.Error()+")")
			_ = s.saveGrant(r.Context(), g)
			writeJSON(w, http.StatusBadGateway, pickAnswer{Message: gl.PickNotOpened, Again: true})
			return
		}
		files = append(files, PickedFile{ID: id, Title: title})
	}
	// The key is spent: a second send of the page opens nothing.
	if _, ok, err := s.KV.Delete(r.Context(), pkPick(h), "-"); err != nil {
		s.fail(w, r, err)
		return
	} else if !ok {
		writeJSON(w, http.StatusNotFound, pickAnswer{Message: gl.PickUnknown})
		return
	}
	g.Picking.KeyHash, g.Picking.Files = "", files
	g.event(s.now(), fmt.Sprintf("%d file(s) picked at %s; waiting for the owner's device to sign them", len(files), vendorName(g)))
	if g.Picking.Change {
		if err := s.saveGrant(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, pickAnswer{Message: gl.PickedChange})
		return
	}
	if s.AppReturn == "" {
		writeJSON(w, http.StatusInternalServerError, pickAnswer{Message: gl.CantConfirm})
		return
	}
	code := oauth.Random(24)
	sum := sha256.Sum256([]byte(code))
	g.ConfirmHash = hex.EncodeToString(sum[:])
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := url.Parse(s.AppReturn)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := u.Query()
	q.Set("tenant", g.Tenant)
	q.Set("grant", g.ID)
	q.Set("confirm", code)
	u.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, pickAnswer{Message: gl.SignedInOpen(vendorName(g)), Link: u.String()})
}

// confirmPicked is the files a sign-in's confirm signs: for an app that
// reaches only picked files, exactly those picked for this sign-in, which
// become the grant's; for any other, none. It says why not, or "".
func confirmPicked(g *Grant, ids []string) string {
	if picked(g) == nil {
		if len(ids) != 0 {
			return "this connection picks no files"
		}
		return ""
	}
	if g.Picking == nil || g.Picking.Change || len(g.Picking.Files) == 0 {
		return "no files were picked for this sign-in"
	}
	if !samePicked(g.Picking.Files, ids) {
		return "the files signed aren't the ones picked"
	}
	g.Picked, g.Picking = g.Picking.Files, nil
	return ""
}

// askPicking is the owner's device asking to change a connected grant's
// picked files: it answers the picker page's link, in this signed answer
// only. The files picked there change nothing until the device signs them.
func (s *Server) askPicking(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	if err := decodeStrict(sr.body, &struct{}{}); err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if picked(g) == nil {
		writeErr(w, http.StatusConflict, "this connection picks no files")
		return
	}
	if g.Status != StatusConnected {
		writeErr(w, http.StatusConflict, "this grant is "+g.Status)
		return
	}
	key, err := s.startPicking(r.Context(), g, true, s.now().Add(pickChangeTTL))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g.event(s.now(), "a change of the picked files was asked "+sr.approval.Who())
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"pick_url": s.pickURL(key), "pick_by": g.Picking.By})
}

// setPicked is the owner's device signing the files picked for a change:
// exactly the files the page sent, which replace the grant's. Every call
// from then on names one of them.
func (s *Server) setPicked(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	var req struct {
		Picked []string `json:"picked"`
	}
	if err := decodeStrict(sr.body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	k := g.Picking
	if picked(g) == nil || g.Status != StatusConnected || k == nil || !k.Change || len(k.Files) == 0 || s.now().After(k.By) {
		writeErr(w, http.StatusConflict, "no picked files are waiting to be signed")
		return
	}
	if !samePicked(k.Files, req.Picked) {
		writeErr(w, http.StatusConflict, "the files signed aren't the ones picked")
		return
	}
	g.Picked, g.Picking = k.Files, nil
	g.event(s.now(), fmt.Sprintf("the picked files changed to %d file(s) %s", len(g.Picked), sr.approval.Who()))
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(r, g))
}

// pickingView is a pick under way as the owner's apps show it: the files
// waiting to be signed, if the page sent them, and by when.
type pickingView struct {
	Files  []PickedFile `json:"files"`
	By     time.Time    `json:"by"`
	Change bool         `json:"change,omitempty"`
}

func pickingOf(g *Grant) *pickingView {
	if g.Picking == nil {
		return nil
	}
	return &pickingView{Files: slices.Clone(g.Picking.Files), By: g.Picking.By, Change: g.Picking.Change}
}

// PickerConfig is Google's picker as planque's page opens it.
type PickerConfig struct {
	APIKey string // a browser key: restricted, not a secret
	AppID  string // the project number of the app's client
}

// readSmall is a picker page's request body, at most 16 KB: more is cut,
// and no longer reads as JSON.
func readSmall(r *http.Request) []byte {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 16<<10))
	return b
}

// awaitPick is a sign-in of an app that reaches only picked files, its
// token kept: nothing is confirmable yet. The owner picks the files on
// planque's page (a redirect, with the pick's key in the fragment), and the
// page then gets the link back to the app with the confirm code. With no
// picker set up, the sign-in is refused and its token revoked.
func (s *Server) awaitPick(w http.ResponseWriter, r *http.Request, g *Grant, tok oauth.Token, lang string, l words.Lines) {
	if s.Picker.APIKey == "" || s.Picker.AppID == "" {
		s.revoke(r.Context(), g)
		s.failGrant(r.Context(), g, "planque has no picker to pick this connection's files with (PLANQUE_GOOGLE_PICKER_KEY)")
		s.page(w, lang, http.StatusServiceUnavailable, l.NotConnected, l.PickUnavailable)
		return
	}
	g.Account, g.ConfirmHash, g.ConfirmBy = tok.Account, "", s.now().Add(signInTTL).UTC()
	g.Status = StatusSignedIn
	if g.Account != "" {
		nameAccountInWords(g)
	}
	key, err := s.startPicking(r.Context(), g, false, g.ConfirmBy)
	if err != nil {
		s.revoke(r.Context(), g)
		s.fail(w, r, err)
		return
	}
	g.event(s.now(), "Signed in to "+vendorName(g)+accountNote(g.Account)+"; waiting for the owner to pick the files")
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.revoke(r.Context(), g)
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, s.pickURL(key), http.StatusSeeOther)
}
