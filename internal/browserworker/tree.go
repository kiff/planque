package browserworker

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// The structured read in the hosted browser (0.2.27): tree.js, the same
// reader as the tafs extension's, run in an isolated world of the page's
// main frame (its DOM, none of the page's script: the page can't see,
// replace or call it), one per document.

//go:embed tree.js
var treeSrc string

// treeJS is tree.js with the consent wall's rule in it (consent.go).
var treeJS = withConsent("tree.js", treeSrc)

// treeWorld is the isolated world's name.
const treeWorld = "planque-tree"

// paymentHosts are the hosts a view act's blocked send fails it for, beyond
// the session's sites: the shared vector's list.
var paymentHosts = []string{"stripe.com", "stripe.network", "paypal.com", "adyen.com", "braintreegateway.com", "checkout.com",
	"klarna.com", "pay.google.com", "mollie.com", "squareup.com", "apple-pay-gateway.apple.com", "pay.amazon.com", "payments.amazon.com", "pay-api.amazon.com"}

// cartPaths are the path words a select or page act's new address is
// refused for: it went to the cart or checkout.
var cartPaths = []string{"cart", "basket", "checkout", "warenkorb", "kasse", "panier", "carrito", "cesta", "カート"}

// treeState is the session's tree reader: the isolated world's context and
// the document it was made for.
type treeState struct {
	ctx    int64
	loader string
	// viewing: a view act runs, and the session's sends are fenced; sent:
	// one to the sites or a payment host was blocked meanwhile; offSite: a
	// page off the sites was asked for meanwhile (a redirect, or a handler's
	// navigation), and refused.
	viewing atomic.Bool
	sent    atomic.Bool
	offSite atomic.Bool
	// stay, while a view act other than a link runs, is the host and path
	// its page started on: the tab's own page loads only as a GET of that
	// host and path, with any query. offPath: a page of the same host at
	// another path was asked for meanwhile, and refused (not_a_view).
	stay    atomic.Pointer[stayAt]
	offPath atomic.Bool
	// sockets watches the session's new WebSockets, once per session;
	// workers are the session's dedicated workers' sessions, watched too.
	sockets sync.Once
	workers sync.Map
}

// stayAt is the address a view act holds the tab's own page to.
type stayAt struct{ host, path string }

// treeContext is the isolated world for the main frame's current document,
// made (and tree.js loaded in it) when the document is new.
func (s *session) treeContext(ctx context.Context) (int64, error) {
	var ft struct {
		FrameTree struct {
			Frame struct {
				ID       string `json:"id"`
				LoaderID string `json:"loaderId"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := s.c.call(ctx, s.sid, "Page.getFrameTree", nil, &ft); err != nil {
		return 0, err
	}
	f := ft.FrameTree.Frame
	if s.tree.ctx != 0 && s.tree.loader == f.LoaderID {
		return s.tree.ctx, nil
	}
	var w struct {
		ExecutionContextID int64 `json:"executionContextId"`
	}
	if err := s.c.call(ctx, s.sid, "Page.createIsolatedWorld", map[string]any{"frameId": f.ID, "worldName": treeWorld, "grantUniveralAccess": false}, &w); err != nil {
		return 0, err
	}
	if _, err := s.treeEval(ctx, w.ExecutionContextID, treeJS); err != nil {
		return 0, err
	}
	s.tree.ctx, s.tree.loader = w.ExecutionContextID, f.LoaderID
	return w.ExecutionContextID, nil
}

// treeEval evaluates expr in the isolated world id and returns its value.
func (s *session) treeEval(ctx context.Context, id int64, expr string) (json.RawMessage, error) {
	var ev struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": expr, "contextId": id, "returnByValue": true}, &ev); err != nil {
		return nil, err
	}
	if ev.Exception != nil {
		return nil, errors.New("the page couldn't be read: " + ev.Exception.Text)
	}
	return ev.Result.Value, nil
}

// treeCall runs one of tree.js's functions with args, in the current
// document's isolated world, and returns its answer as JSON.
func (s *session) treeCall(ctx context.Context, fn string, args ...any) (json.RawMessage, error) {
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		id, err := s.treeContext(ctx)
		if err != nil {
			last = err
		} else {
			b, _ := json.Marshal(args)
			raw, err := s.treeEval(ctx, id, "JSON.stringify(globalThis.__planqueTree."+fn+"(..."+string(b)+"))")
			if err == nil {
				var out string
				if json.Unmarshal(raw, &out) == nil {
					return s.whole([]byte(out)), nil
				}
				return nil, errors.New("the page couldn't be read")
			}
			last = err
		}
		// The document moved on under the call: a new world for the new one.
		s.tree.ctx = 0
		if err := s.ready(ctx); err != nil {
			return nil, err
		}
	}
	return nil, last
}

// whole is a structured answer that says so where the page may not be whole
// (browser.Page.Waiting and Short).
func (s *session) whole(read json.RawMessage) json.RawMessage {
	var a map[string]json.RawMessage
	waiting, short := s.c.waiting(), s.c.short()
	if !waiting && !short || json.Unmarshal(read, &a) != nil || a["read_id"] == nil {
		return read
	}
	if waiting {
		a["waiting"] = json.RawMessage("true")
	}
	if short {
		a["short"] = json.RawMessage("true")
	}
	b, err := json.Marshal(a)
	if err != nil {
		return read
	}
	return b
}

// ReadPage reads the open page as a tree (browser.TreeRead).
func (s *session) ReadPage(ctx context.Context, r browser.TreeRequest) (json.RawMessage, error) {
	if s.closed {
		return nil, errors.New("the session is closed")
	}
	ctx, cancel := context.WithTimeout(ctx, s.wait)
	defer cancel()
	opts := map[string]any{"sites": s.sites}
	if r.Ref != "" {
		opts["ref"] = r.Ref
	}
	if r.From != "" {
		opts["from"], opts["fromPrint"] = r.From, r.FromPrint
	}
	if r.MaxElements > 0 {
		opts["max"] = r.MaxElements
	}
	// What's still on its way is on the page that's read. A document that
	// never completes is read as it stands.
	s.c.quiet(ctx, pageQuiet, pageQuietMost)
	if r.Query != "" {
		return s.treeCall(ctx, "find", r.Query, map[string]any{"sites": s.sites})
	}
	return s.treeCall(ctx, "readPage", opts)
}

// View runs a view act on the open page, fenced: while it runs, every send
// (a request that isn't a GET or HEAD) is failed, and one to the session's
// sites or a payment host fails the act (sent_data), and so does a new
// WebSocket, which no pause sees. It answers with the read after it, saying whether the address
// changed (in_address).
func (s *session) View(ctx context.Context, v browser.ViewRequest) (json.RawMessage, error) {
	if s.closed {
		return nil, errors.New("the session is closed")
	}
	if s.rest.resting() {
		return nil, browser.ErrResting
	}
	ctx, cancel := context.WithTimeout(ctx, s.wait)
	defer cancel()
	defer s.during(ctx)()
	s.dropOpenHold("a new act")
	s.fence.arm()
	s.c.acted()
	before, err := s.address(ctx)
	if err != nil {
		return nil, err
	}
	s.tree.sent.Store(false)
	s.tree.offSite.Store(false)
	s.tree.offPath.Store(false)
	// Every view act but a link (which goes where it says, on the sites) is
	// held to the host and path its page is on: what makes a menu item, an
	// option or a check a view is that it sends nothing and only the query
	// (or the fragment) changes. An action behind a GET (/logout,
	// /orders/123/cancel) changes the path.
	s.tree.stay.Store(nil)
	var held *stayAt
	if v.Kind != browser.ViewLink {
		b, err := url.Parse(before)
		if err != nil || b.Scheme != "https" || b.Hostname() == "" {
			return treeError(browser.CodeNotAView), nil
		}
		held = &stayAt{host: strings.TrimSuffix(strings.ToLower(b.Hostname()), "."), path: b.EscapedPath()}
		s.tree.stay.Store(held)
	}
	defer s.tree.stay.Store(nil)
	s.tree.viewing.Store(true)
	// A WebSocket isn't a request the pause sees, and Chrome's blocked URLs
	// don't stop its handshake: a new one while the act runs fails the act
	// as a send (sent_data), whatever it carries.
	s.tree.sockets.Do(func() { s.c.handle(s.watchSockets) })
	// And while the act runs, the session's proxy opens no new connection,
	// so no socket's handshake reaches a site, the page's or a worker's.
	if s.proxy != nil {
		s.proxy.Hold(true)
		defer s.proxy.Hold(false)
	}
	defer s.tree.viewing.Store(false)
	s.clearAgentRefusal()
	opts := map[string]any{"sites": s.sites, "kind": v.Kind}
	if v.Choose != "" {
		opts["choose"] = v.Choose
	}
	raw, err := s.treeCall(ctx, "viewAct", v.Ref, v.ReadID, opts)
	if err != nil {
		return nil, err
	}
	var done struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Wall  string `json:"wall"`
	}
	if json.Unmarshal(raw, &done) != nil || !done.OK {
		if done.Error == browser.CodeConsentWall {
			// A banner over the target: its name, masked, goes with the code.
			b, _ := json.Marshal(map[string]string{"error": done.Error, "wall": browser.WallName(done.Wall)})
			return b, nil
		}
		return treeError(cmpOr(done.Error, "page_unresponsive")), nil
	}
	// The page's handlers, or the navigation, run their course.
	time.Sleep(300 * time.Millisecond)
	if err := s.ready(ctx); err != nil {
		return nil, err
	}
	if s.tree.sent.Load() {
		return treeError(browser.CodeSentData), nil
	}
	if s.tree.offSite.Load() {
		s.clearAgentRefusal()
		return treeError(browser.CodeOffSite), nil
	}
	if s.tree.offPath.Load() {
		s.clearAgentRefusal()
		return treeError(browser.CodeNotAView), nil
	}
	if err := s.agentRefusal(); err != nil {
		return nil, err
	}
	after, err := s.address(ctx)
	if err != nil {
		return nil, err
	}
	u, _ := url.Parse(after)
	if u == nil || u.Scheme != "https" || !listed(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), s.sites) {
		// A navigation that needed a new connection while they were held
		// lands on the browser's error page: that's the hold, not a page off
		// the sites.
		if s.proxy != nil && s.proxy.Held() > 0 && (u == nil || u.Scheme != "https") {
			return treeError(browser.CodeConnectionHeld), nil
		}
		return treeError(browser.CodeOffSite), nil
	}
	moved := after != before
	// The page's own history (pushState, replaceState) moves the address
	// with no request the fence sees: a view act that ends at another host
	// or path than its page's isn't a view either.
	if held != nil && (strings.TrimSuffix(strings.ToLower(u.Hostname()), ".") != held.host || u.EscapedPath() != held.path) {
		return treeError(browser.CodeNotAView), nil
	}
	if moved && v.Kind != browser.ViewLink && cartPath(u) {
		return treeError(browser.CodeRefusedWrd), nil
	}
	read, err := s.treeCall(ctx, "readPage", map[string]any{"sites": s.sites})
	if err != nil {
		return nil, err
	}
	// A send that went during the read still fails the act. A load the hold
	// stopped during the read isn't checked again here: a stopped load never
	// changes the page, so the read is the page as it is, and one stopped
	// just after the read would go unnoticed all the same. What holds the
	// act is the stop itself, not its answer.
	if s.tree.sent.Load() {
		return treeError(browser.CodeSentData), nil
	}
	var page map[string]json.RawMessage
	if json.Unmarshal(read, &page) != nil {
		return nil, errors.New("the page couldn't be read")
	}
	if _, bad := page["error"]; bad {
		return read, nil
	}
	page["in_address"], _ = json.Marshal(moved)
	return json.Marshal(page)
}

// viewBlocks is the fence on a request while a view act runs: true when
// it's a send, or a page or frame off the session's sites, which is then
// failed. A send to the sites or a payment host marks the act as having
// sent data; a page off the sites, as having left them. While a view act
// other than a link runs (stay), the tab's own page (main) is held to its
// host and path too: a GET of the same https host and path, with any
// query, goes on; another host, a subdomain included, is off_site, and
// the same host at another path not_a_view. So is a frame's page on that
// same host: a frame is as good a way to load an action behind a GET as
// the tab. A frame on another host of the sites isn't held. A send to the
// same address is left to the send fence below.
func (s *session) viewBlocks(method, raw, kind string, main bool) bool {
	if !s.tree.viewing.Load() {
		return false
	}
	host := ""
	u, err := url.Parse(raw)
	if err == nil {
		host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	}
	if kind == "Document" && !listed(host, s.sites) {
		s.tree.offSite.Store(true)
		return true
	}
	if at := s.tree.stay.Load(); at != nil && kind == "Document" && (main || host == at.host) {
		switch {
		case u == nil || u.Scheme != "https" || host != at.host:
			s.tree.offSite.Store(true)
			return true
		case u.EscapedPath() != at.path:
			s.tree.offPath.Store(true)
			return true
		}
	}
	if method == "GET" || method == "HEAD" {
		return false
	}
	if listed(host, s.sites) || listed(host, paymentHosts) {
		s.tree.sent.Store(true)
	}
	return true
}

// address is the page's address now.
func (s *session) address(ctx context.Context) (string, error) {
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": "location.href", "returnByValue": true}, &ev); err != nil {
		return "", err
	}
	return ev.Result.Value, nil
}

// cartPath says an address's path holds a cart or checkout word.
func cartPath(u *url.URL) bool {
	path := strings.ToLower(u.Path)
	for _, w := range cartPaths {
		ascii := strings.Trim(w, "abcdefghijklmnopqrstuvwxyz") == ""
		if !ascii {
			if strings.Contains(path, w) {
				return true
			}
			continue
		}
		for i := 0; ; {
			j := strings.Index(path[i:], w)
			if j < 0 {
				break
			}
			j += i
			before := j == 0 || !isLetter(path[j-1])
			after := j+len(w) == len(path) || !isLetter(path[j+len(w)])
			if before && after {
				return true
			}
			i = j + 1
		}
	}
	return false
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' }

// treeError is a structured step's refusal, as tree.js answers one.
func treeError(code string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"error": code})
	return b
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// watchSockets marks the view act or step running on this session as a
// send when its page opens a WebSocket meanwhile.
func (s *session) watchSockets(m cdpMessage) {
	if m.Method != "Network.webSocketCreated" {
		return
	}
	if _, worker := s.tree.workers.Load(m.SessionID); m.SessionID != s.sid && !worker {
		return
	}
	if s.tree.viewing.Load() {
		s.tree.sent.Store(true)
	}
	var ws struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(m.Params, &ws)
	s.fence.socket(ws.URL)
}
