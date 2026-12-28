package browserworker

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	_ "embed"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
)

// A held send, kept for the person (browser.HoldContract; work design
// "held-send hand-over"). When the session holds sends (Start.HoldSends), a
// step's first send to one of the session's sites that the send fence holds
// is left paused in the browser instead of failed, and the step answers at
// once with the hold's id and digest. One hold is kept at a time, and a new
// act fails the one that waits; every other held send is failed, as before, and the fence stays armed
// throughout: a release lets that one request go, and disarms nothing.
//
// A body is kept only if the worker reads it in full (form-urlencoded or
// JSON, at most HeldMaxBody bytes, HeldMaxFields fields and HeldMaxValue
// characters a value), so the person sees what would be sent and the
// release is exact; and only if nothing ties it to a password on the page,
// checked in the page itself at the hold, in an isolated world the page's
// script can't reach:
//  1. a body key (at any depth) or a query name is the name of a field the
//     page marks as a password;
//  2. a value anywhere in the body or the query is such a field's value;
//  3. such a field holds a value at all: a taf never types a password, so a
//     filled one is the person's own sign-in, still on the page.
//
// Either failing, the request is failed as before, and the step says why
// (HeldSendError.Unshown). A password the page's script kept in memory and
// sends encoded or split is beyond these checks; it can only come from the
// person's own sign-in in the same session, never from a taf.
//
// The release continues the paused request as it was paused: its method,
// address and body are never given again, so none can change. A session
// with an agent signs it as every request it sends is signed, with headers
// only, after the same robots.txt check as any page.

// errHeldInput is an input other than a scroll while a held send waits.
var errHeldInput = errors.New("a held send's view takes scrolling only")

// holdDecideMost bounds the judging of a hold (the body's read and the
// page's check): past it, the step answers without one.
const holdDecideMost = 3 * time.Second

// holdCheckWait bounds the page's password check: a page whose main thread
// is stuck isn't checked, and its send isn't kept.
const holdCheckWait = 2 * time.Second

// holdWindow is browser.HoldWindow, shorter in tests.
var holdWindow = browser.HoldWindow

// sendHold is the paused request, as it was paused.
type sendHold struct {
	id     string
	sid    string // the frame's CDP session that paused it
	req    requestPaused
	body   []byte
	origin string
	path   string // escaped, without the query
	digest string
	at     time.Time
	// secret are the names of the fields the page marks as a card or a
	// code, read at the hold: their values are masked in the view.
	secret map[string]bool
	done   bool
	timer  *time.Timer
}

// holdState is the session's one hold, and its keep.
type holdState struct {
	mu sync.Mutex
	h  *sendHold
	// judging: a hold is being judged; no other is made meanwhile.
	judging bool
	// keepUntil is when the session may be ended for being idle again
	// (unix ns): planque keeps a session it holds as a view.
	keepUntil int64
	// snap is the main frame's fields as heldJS read them at the step's
	// start (prepareHold): a form's own post pauses mid-navigation, when
	// its page answers nothing, so its check is that read. A step never
	// types into a password field (CodeSecretField), so the step itself
	// can't have changed one.
	snap   *pageSecrets
	snapOf string // the frame it was read in
	// own is the isolated world that keeps what stood in the main frame's
	// markup at the step's start, and doc the document it was read of
	// (ownsend.go); typed is what steps typed, and byHand says that somebody
	// used the live view, whose typing nobody here reads.
	own    int64
	doc    string
	typed  typedText
	byHand bool
}

// prepareHold reads the main frame's fields for a hold's check before a
// step acts: a page that gives none has its navigation's send failed.
func (s *session) prepareHold(ctx context.Context) {
	if !s.fence.holding {
		return
	}
	var ft struct {
		FrameTree struct {
			Frame struct {
				ID       string `json:"id"`
				LoaderID string `json:"loaderId"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	var snap *pageSecrets
	tctx, cancel := context.WithTimeout(ctx, holdCheckWait)
	defer cancel()
	if s.c.call(tctx, s.sid, "Page.getFrameTree", nil, &ft) == nil {
		if sec, err := s.readSecrets(tctx, s.sid, ft.FrameTree.Frame.ID); err == nil {
			snap = &sec
		}
	}
	own := int64(0)
	if snap != nil {
		own = s.keepOwn(tctx, ft.FrameTree.Frame.ID)
	}
	s.holds.mu.Lock()
	s.holds.snap, s.holds.snapOf = snap, ft.FrameTree.Frame.ID
	s.holds.own, s.holds.doc = own, ft.FrameTree.Frame.LoaderID
	s.holds.mu.Unlock()
}

// secretsFor is the check of the page whose frame paused p: read now, or,
// for the main frame's own navigation (a form's post), the read made at
// the step's start.
func (s *session) secretsFor(ctx context.Context, sid string, p requestPaused) (pageSecrets, error) {
	if sid == s.sid && p.ResourceType == "Document" {
		s.holds.mu.Lock()
		defer s.holds.mu.Unlock()
		if s.holds.snap == nil || s.holds.snapOf != p.FrameID {
			return pageSecrets{}, errors.New("the page wasn't read before the step")
		}
		return *s.holds.snap, nil
	}
	return s.readSecrets(ctx, sid, p.FrameID)
}

// heldDigest is the request's digest: SHA-256 over the method, the origin,
// the path and query, and bodySum, each length-prefixed so no two requests
// share one.
func heldDigest(method, origin, pathQuery, body string) string {
	return prefixed(strings.ToUpper(method), origin, pathQuery, body)
}

// prefixed is the SHA-256 of parts, each with its length before it.
func prefixed(parts ...string) string {
	d := sha256.New()
	for _, part := range parts {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		d.Write(n[:])
		d.Write([]byte(part))
	}
	return hex.EncodeToString(d.Sum(nil))
}

// bodySum is a body's own SHA-256: of its bytes, or, for one in parts, of each
// part in its order, its headers and its value. The browser writes a new
// boundary between them each time, so the same form sent anew has other bytes
// and says the same.
func bodySum(headers map[string]string, body []byte) string {
	if parts, ok := bodyParts(string(body), boundaryOf(headers)); ok {
		all := []string{"parts"}
		for _, p := range parts {
			for _, k := range slices.Sorted(maps.Keys(p.header)) {
				all = append(all, k, prefixed(p.header[k]...))
			}
			all = append(all, "", p.value)
		}
		return prefixed(all...)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// pausedBody is the paused request's body as the browser will send it, or
// false when the pause doesn't give it whole: the entries' bytes, which must
// agree with the text given beside them.
func pausedBody(p requestPaused) ([]byte, bool) {
	if !p.Request.HasPostData {
		return nil, true
	}
	if len(p.Request.PostDataEntries) > 0 {
		var b bytes.Buffer
		for _, e := range p.Request.PostDataEntries {
			if e.Bytes == "" {
				return nil, false
			}
			raw, err := base64.StdEncoding.DecodeString(e.Bytes)
			if err != nil {
				return nil, false
			}
			b.Write(raw)
		}
		if p.Request.PostData != "" && p.Request.PostData != b.String() {
			return nil, false
		}
		return b.Bytes(), true
	}
	if p.Request.PostData == "" {
		return nil, false
	}
	return []byte(p.Request.PostData), true
}

// heldPair is one name and value of a body or a query.
type heldPair struct{ name, value string }

// readBody is the body's fields, or false when it isn't one the worker
// reads in full: form-urlencoded or JSON (keys as dotted paths), within the
// limits. An empty body has none.
func readBody(headers map[string]string, body []byte) ([]heldPair, []string, bool) {
	if len(body) == 0 {
		return nil, nil, true
	}
	if len(body) > browser.HeldMaxBody || !utf8.Valid(body) {
		return nil, nil, false
	}
	ct := ""
	for k, v := range headers {
		if strings.EqualFold(k, "Content-Type") {
			ct = v
		}
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return nil, nil, false
	}
	switch {
	case mt == browser.FormMultipart:
		pairs, ok := multipartPairs(string(body), params["boundary"])
		return pairs, nil, ok
	case mt == "application/x-www-form-urlencoded":
		pairs, ok := readQuery(string(body))
		return pairs, nil, ok
	case mt == "application/json" || strings.HasSuffix(mt, "+json"):
		// A key an object repeats is read once by a map, while the request
		// carries every value: such a body isn't read in full.
		if !jsonKeysOnce(body) {
			return nil, nil, false
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) != nil || dec.More() {
			return nil, nil, false
		}
		var pairs []heldPair
		var keys []string
		if !flatten("", v, &pairs, &keys) {
			return nil, nil, false
		}
		return pairs, keys, fieldsFit(pairs)
	}
	return nil, nil, false
}

// jsonKeysOnce is whether body is one JSON value in which no object, at any
// depth, names a key twice (as the decoder reads keys, escapes undone).
func jsonKeysOnce(body []byte) bool {
	type level struct {
		seen    map[string]bool // nil in an array
		wantKey bool
	}
	var stack []*level
	// valueEnds is a value read in full: in an object, a key comes next.
	valueEnds := func() {
		if n := len(stack); n > 0 && stack[n-1].seen != nil {
			stack[n-1].wantKey = true
		}
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return len(stack) == 0
		}
		if err != nil {
			return false
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{':
				stack = append(stack, &level{seen: map[string]bool{}, wantKey: true})
			case '[':
				stack = append(stack, &level{})
			default:
				stack = stack[:len(stack)-1]
				valueEnds()
			}
		case string:
			if n := len(stack); n > 0 && stack[n-1].seen != nil && stack[n-1].wantKey {
				if stack[n-1].seen[t] {
					return false
				}
				stack[n-1].seen[t], stack[n-1].wantKey = true, false
				continue
			}
			valueEnds()
		default:
			valueEnds()
		}
	}
}

// readQuery is a form's or a query's pairs, in their order, or false when
// it isn't well formed or doesn't fit.
func readQuery(raw string) ([]heldPair, bool) {
	var pairs []heldPair
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		name, err1 := url.QueryUnescape(k)
		value, err2 := url.QueryUnescape(v)
		if err1 != nil || err2 != nil {
			return nil, false
		}
		pairs = append(pairs, heldPair{name, value})
	}
	return pairs, fieldsFit(pairs)
}

func fieldsFit(pairs []heldPair) bool {
	if len(pairs) > browser.HeldMaxFields {
		return false
	}
	for _, p := range pairs {
		if utf8.RuneCountInString(p.value) > browser.HeldMaxValue || utf8.RuneCountInString(p.name) > browser.HeldMaxValue {
			return false
		}
	}
	return true
}

// flatten is JSON's leaves as dotted paths, and every object key at any
// depth (keys), within HeldMaxFields.
func flatten(path string, v any, pairs *[]heldPair, keys *[]string) bool {
	join := func(k string) string {
		if path == "" {
			return k
		}
		return path + "." + k
	}
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			*pairs = append(*pairs, heldPair{path, "{}"})
		}
		names := make([]string, 0, len(x))
		for k := range x {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			*keys = append(*keys, k)
			if !flatten(join(k), x[k], pairs, keys) {
				return false
			}
		}
	case []any:
		if len(x) == 0 {
			*pairs = append(*pairs, heldPair{path, "[]"})
		}
		for i, e := range x {
			if !flatten(join(strconv.Itoa(i)), e, pairs, keys) {
				return false
			}
		}
	case string:
		*pairs = append(*pairs, heldPair{path, x})
	case json.Number:
		*pairs = append(*pairs, heldPair{path, x.String()})
	case bool:
		*pairs = append(*pairs, heldPair{path, strconv.FormatBool(x)})
	case nil:
		*pairs = append(*pairs, heldPair{path, "null"})
	}
	return len(*pairs) <= browser.HeldMaxFields
}

//go:embed held.js
var heldJS string

// pageSecrets is what the page's own fields say at the hold, read in an
// isolated world: each password field's name, id and value, and the names
// of its card and code fields. Values never leave the worker.
type pageSecrets struct {
	Passwords []struct {
		Name  string `json:"n"`
		ID    string `json:"i"`
		Value string `json:"v"`
	} `json:"p"`
	Secret []string `json:"s"`
}

// readSecrets checks the page of the frame that paused the request.
func (s *session) readSecrets(ctx context.Context, sid, frame string) (pageSecrets, error) {
	ctx, cancel := context.WithTimeout(ctx, holdCheckWait)
	defer cancel()
	var out pageSecrets
	var world struct {
		ID int64 `json:"executionContextId"`
	}
	if err := s.c.call(ctx, sid, "Page.createIsolatedWorld", map[string]any{"frameId": frame, "worldName": "planque-held", "grantUniveralAccess": false}, &world); err != nil {
		return out, err
	}
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		Exception *struct{} `json:"exceptionDetails"`
	}
	if err := s.c.call(ctx, sid, "Runtime.evaluate", map[string]any{"expression": heldJS, "contextId": world.ID, "returnByValue": true}, &ev); err != nil {
		return out, err
	}
	if ev.Exception != nil {
		return out, errors.New("the page's fields couldn't be read")
	}
	return out, json.Unmarshal([]byte(ev.Result.Value), &out)
}

// passwordTied says why the request is tied to a password on the page, or
// "": by a field's name (1), by its value (2), or because it holds one (3),
// checked in that order. It names the rule only, never a value.
func passwordTied(sec pageSecrets, pairs []heldPair, keys []string, query []heldPair) string {
	all := append(append([]heldPair(nil), pairs...), query...)
	for _, pw := range sec.Passwords {
		// 1: a key at any depth, a form's or a query's name.
		for _, name := range []string{pw.Name, pw.ID} {
			if name == "" {
				continue
			}
			for _, k := range keys {
				if strings.EqualFold(k, name) {
					return "name"
				}
			}
			for _, p := range all {
				last := p.name
				if i := strings.LastIndex(last, "."); i >= 0 {
					last = last[i+1:]
				}
				if strings.EqualFold(p.name, name) || strings.EqualFold(last, name) {
					return "name"
				}
			}
		}
		// 2: its value anywhere in the body or the query.
		if pw.Value != "" {
			for _, p := range all {
				if p.value == pw.Value {
					return "value"
				}
			}
		}
	}
	// 3: a filled password field.
	for _, pw := range sec.Passwords {
		if pw.Value != "" {
			return "filled"
		}
	}
	return ""
}

// hold judges the step's first held send for the person (h, from the
// fence): it keeps the request paused and answers true, or answers false
// and the caller fails it. It always ends the fence's judging.
func (s *session) hold(ctx context.Context, sid string, p requestPaused, h *browser.HeldSendError) bool {
	hold, digest, unshown := "", "", ""
	defer func() { s.fence.decided(h, hold, digest, unshown) }()
	// One hold at a time: while one waits, or one is being judged, every
	// other held send is failed.
	s.holds.mu.Lock()
	if s.holds.judging || s.holds.h != nil && !s.holds.h.done {
		s.holds.mu.Unlock()
		return false
	}
	s.holds.judging = true
	s.holds.mu.Unlock()
	defer func() {
		s.holds.mu.Lock()
		s.holds.judging = false
		s.holds.mu.Unlock()
	}()
	u, err := url.Parse(p.Request.URL)
	if err != nil || u.Host == "" {
		return false
	}
	body, whole := pausedBody(p)
	pairs, keys, readable := readBody(p.Request.Headers, body)
	query, qok := readQuery(u.RawQuery)
	if !whole || !readable || !qok || len(pairs)+len(query) > browser.HeldMaxFields {
		unshown = browser.UnshownUnreadable
		s.log().Info("a held send wasn't kept: its body isn't read in full", slog.String("origin", sendOrigin(u)), slog.String("method", p.Request.Method))
		return false
	}
	sec, err := s.secretsFor(ctx, sid, p)
	if err != nil {
		unshown = browser.UnshownUnreadable
		s.log().Info("a held send wasn't kept: the page couldn't be checked", slog.String("origin", sendOrigin(u)), logerr.Err(err))
		return false
	}
	if rule := passwordTied(sec, pairs, keys, query); rule != "" {
		unshown = browser.UnshownPassword
		s.log().Info("a held send wasn't kept: it's tied to a password on the page", slog.String("origin", sendOrigin(u)), slog.String("by", rule))
		return false
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	pathQuery := path
	if u.RawQuery != "" {
		pathQuery += "?" + u.RawQuery
	}
	kept := &sendHold{id: "hs_" + rand.Text(), sid: sid, req: p, body: body, origin: sendOrigin(u), path: path, at: time.Now(), secret: map[string]bool{}}
	kept.digest = heldDigest(p.Request.Method, kept.origin, pathQuery, bodySum(p.Request.Headers, body))
	for _, n := range sec.Secret {
		kept.secret[strings.ToLower(n)] = true
	}
	mark := s.markOf(ctx, sid, p, u, pairs, query)
	s.c.waits(sid, p.NetworkID, false)
	s.holds.mu.Lock()
	s.holds.h = kept
	// Past the window, the request is failed: nothing waits paused for ever.
	kept.timer = time.AfterFunc(holdWindow, func() { _ = s.failHold(kept.id, "lapsed") })
	s.holds.mu.Unlock()
	s.log().Info("a held send was kept for the person", slog.String("origin", kept.origin), slog.String("method", p.Request.Method))
	s.fence.marked(h, mark)
	hold, digest = kept.id, kept.digest
	return true
}

// failHold fails the hold's request, if it's still paused; why is for the
// log only.
func (s *session) failHold(id, why string) error {
	s.holds.mu.Lock()
	defer s.holds.mu.Unlock()
	h := s.holds.h
	if h == nil || h.id != id || h.done {
		return browser.ErrHeldGone
	}
	h.done = true
	h.timer.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.blocked.Add(1)
	_ = s.c.call(ctx, h.sid, "Fetch.failRequest", map[string]any{"requestId": h.req.RequestID, "errorReason": "BlockedByClient"}, nil)
	s.log().Info("a held send was failed: nothing was sent", slog.String("origin", h.origin), slog.String("why", why))
	return nil
}

// dropOpenHold fails the session's hold, if one is open: a new act, or the
// session's end.
func (s *session) dropOpenHold(why string) {
	s.holds.mu.Lock()
	h := s.holds.h
	s.holds.mu.Unlock()
	if h != nil {
		_ = s.failHold(h.id, why)
	}
}

// holdOpen says the session holds a send now.
func (s *session) holdOpen() bool {
	s.holds.mu.Lock()
	defer s.holds.mu.Unlock()
	return s.holds.h != nil && !s.holds.h.done
}

// holdingNavigation says the open hold is the main frame's own navigation
// (a form's post): the page is mid-navigation, and the browser answers no
// read of it until the navigation goes on or is failed.
func (s *session) holdingNavigation() bool {
	s.holds.mu.Lock()
	defer s.holds.mu.Unlock()
	h := s.holds.h
	return h != nil && !h.done && h.sid == s.sid && h.req.ResourceType == "Document"
}

// Held is the open hold, as the view shows it (browser.Holder): its fields
// read from the paused request, with secrets masked.
func (s *session) Held(ctx context.Context) (browser.HeldView, error) {
	s.holds.mu.Lock()
	defer s.holds.mu.Unlock()
	h := s.holds.h
	if h == nil || h.done || time.Since(h.at) >= holdWindow {
		return browser.HeldView{}, browser.ErrHeldGone
	}
	pairs, _, _ := readBody(h.req.Request.Headers, h.body)
	u, _ := url.Parse(h.req.Request.URL)
	query, _ := readQuery(u.RawQuery)
	view := browser.HeldView{Hold: h.id, Digest: h.digest, Method: strings.ToUpper(h.req.Request.Method), Origin: h.origin, Path: h.path, Held: h.at.UTC(),
		Fields: shownFields(pairs, h.secret), Query: shownFields(query, h.secret)}
	if view.Fields == nil {
		view.Fields = []browser.HeldField{}
	}
	return view, nil
}

// shownFields are pairs as the view shows them.
func shownFields(pairs []heldPair, secret map[string]bool) []browser.HeldField {
	var out []browser.HeldField
	for _, p := range pairs {
		last := p.name
		if i := strings.LastIndex(last, "."); i >= 0 {
			last = last[i+1:]
		}
		if secret[strings.ToLower(p.name)] || secret[strings.ToLower(last)] || tokenShaped(p.value) || browser.MaskText(p.value) != p.value {
			out = append(out, maskedField(p.name, p.value))
			continue
		}
		out = append(out, browser.HeldField{Name: p.name, Value: p.value})
	}
	return out
}

// maskedField is a secret's length and last 4 characters (its length only
// when it has 8 or fewer): never hidden whole, so the person can still tell
// the account it goes to.
func maskedField(name, value string) browser.HeldField {
	r := []rune(value)
	f := browser.HeldField{Name: name, Masked: true, Length: len(r)}
	if len(r) > 8 {
		f.Last4 = string(r[len(r)-4:])
	}
	return f
}

// tokenShaped: 20 or more characters, no space, letters and digits both.
func tokenShaped(v string) bool {
	if utf8.RuneCountInString(v) < 20 {
		return false
	}
	letter, digit := false, false
	for _, c := range v {
		switch {
		case unicode.IsSpace(c):
			return false
		case unicode.IsLetter(c):
			letter = true
		case unicode.IsDigit(c):
			digit = true
		}
	}
	return letter && digit
}

// Release lets the hold's request go on as it was paused (browser.Holder),
// once: only if hold and digest are the open hold's and its window hasn't
// ended. A digest that isn't the hold's, or a lapsed window, fails it. The
// check and the release are one, under the hold's lock, so two presses
// release one request at most.
func (s *session) Release(ctx context.Context, hold, digest string) (browser.Page, error) {
	if s.closed {
		return browser.Page{}, browser.ErrHeldGone
	}
	if s.rest.resting() {
		return browser.Page{}, browser.ErrResting
	}
	if err := s.releaseHeld(ctx, hold, digest); err != nil {
		return browser.Page{}, err
	}
	// The page after: what the released request brought, read as any page.
	ctx, cancel := context.WithTimeout(ctx, s.wait)
	defer cancel()
	_ = s.ready(ctx)
	return s.page(ctx)
}

func (s *session) releaseHeld(ctx context.Context, hold, digest string) error {
	s.holds.mu.Lock()
	defer s.holds.mu.Unlock()
	h := s.holds.h
	if h == nil || h.id != hold || h.done {
		return browser.ErrHeldGone
	}
	fail := func(why string, err error) error {
		h.done = true
		h.timer.Stop()
		s.blocked.Add(1)
		_ = s.c.call(context.WithoutCancel(ctx), h.sid, "Fetch.failRequest", map[string]any{"requestId": h.req.RequestID, "errorReason": "BlockedByClient"}, nil)
		s.log().Info("a held send was failed: nothing was sent", slog.String("origin", h.origin), slog.String("why", why))
		return err
	}
	if len(digest) != len(h.digest) || subtle.ConstantTimeCompare([]byte(digest), []byte(h.digest)) != 1 {
		return fail("its digest wasn't the hold's", browser.ErrHeldMismatch)
	}
	if time.Since(h.at) >= holdWindow {
		return fail("its window ended", browser.ErrHeldLapsed)
	}
	h.done = true
	h.timer.Stop()
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// The page waits for its answer again (drawn.go).
	s.c.waits(h.sid, h.req.NetworkID, true)
	if err := s.proceed(cctx, h.sid, h.req, s.rest.now()); err != nil {
		s.c.waits(h.sid, h.req.NetworkID, false)
		// The page stopped waiting (a navigation, its own timeout, a closed
		// frame), or robots.txt refused the page: nothing was sent.
		s.log().Info("a held send couldn't be released: nothing was sent", slog.String("origin", h.origin), logerr.Err(err))
		return browser.ErrHeldGone
	}
	s.log().Info("a held send was released by the person", slog.String("origin", h.origin))
	return nil
}

// Drop fails the hold's request (browser.Holder): Don't send, Not now.
func (s *session) Drop(_ context.Context, hold string) error {
	return s.failHold(hold, "the person didn't send it")
}

// Keep keeps the session from its idle end until until (browser.Keeper),
// at most a hold's window from now.
func (s *session) Keep(_ context.Context, until time.Time) error {
	if most := time.Now().Add(holdWindow + time.Minute); until.After(most) {
		until = most
	}
	s.holds.mu.Lock()
	defer s.holds.mu.Unlock()
	if until.UnixNano() > s.holds.keepUntil {
		s.holds.keepUntil = until.UnixNano()
	}
	return nil
}

// keptUntil is when the session may be ended for being idle: its keep, or
// an open hold's window.
func (s *session) keptUntil() time.Time {
	s.holds.mu.Lock()
	defer s.holds.mu.Unlock()
	t := time.Unix(0, s.holds.keepUntil)
	if h := s.holds.h; h != nil && !h.done {
		if end := h.at.Add(holdWindow + time.Minute); end.After(t) {
			t = end
		}
	}
	return t
}
