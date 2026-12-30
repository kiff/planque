package browserworker

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
)

//go:embed page.js
var pageJS string

//go:embed step.js
var stepSrc string

// readJS is page.js as a read: its formWant bound to null around it, so no
// name the page sets stands in (formGuardJS binds a mark instead).
var readJS = "((formWant) => " + strings.TrimSpace(pageJS) + ")(null)"

// formGuardJS is page.js arming the submit guard for mark (formhold.go):
// it reads nothing and answers "armed".
func formGuardJS(mark browser.FormMark) string {
	b, _ := json.Marshal(mark)
	return "((formWant) => " + strings.TrimSpace(pageJS) + ")(" + string(b) + ")"
}

// stepJS is step.js with the consent wall's rule in it (consent.go).
var stepJS = withConsent("step.js", stepSrc)

// noWebRTC takes WebRTC away from a document: a page's script can't open
// a peer connection, so no UDP leaves the browser for any address.
// rememberPasswords marks, from before a document's own script runs, every
// input whose type leaves password (a page's "show password" toggle), with
// data-planque-was-password: both page reads (page.js, tree.js) keep it a
// password from then on, so its value is never read out. tafs's extension
// keeps the same rule (vectors/page-look.json, a field that was ever a
// password). It's added beside noWebRTC to every document and frame, and it
// watches every shadow root, open or closed, as attachShadow makes it. A
// root the parser makes (<template shadowrootmode>) isn't watched: a field
// there is a password by its type or its words.
const rememberPasswords = `(() => {
  if (window.__planquePasswords) return;
  Object.defineProperty(window, "__planquePasswords", { value: true });
  const mark = (el) => { try { el.setAttribute("data-planque-was-password", ""); } catch (e) {} };
  const opts = { subtree: true, attributes: true, attributeFilter: ["type"], attributeOldValue: true };
  const mo = new MutationObserver((records) => {
    for (const r of records) {
      if (r.target.localName === "input" && String(r.oldValue || "").trim().toLowerCase() === "password") mark(r.target);
    }
  });
  mo.observe(document, opts);
  // An observer on the document doesn't see into a shadow root, open or
  // closed: each is watched too, as it's made.
  const attach = Element.prototype.attachShadow;
  Object.defineProperty(Element.prototype, "attachShadow", { writable: true, configurable: true, value: function attachShadow(...args) {
    const root = attach.apply(this, args);
    try { mo.observe(root, opts); } catch (e) {}
    return root;
  } });
})();`

const noWebRTC = `(() => {
	for (const name of ['RTCPeerConnection', 'webkitRTCPeerConnection', 'RTCDataChannel', 'RTCIceCandidate', 'RTCSessionDescription', 'RTCDtlsTransport', 'RTCIceTransport', 'RTCSctpTransport']) {
		try { Object.defineProperty(window, name, {value: undefined, writable: false, configurable: false}); } catch (e) {}
	}
	try { Object.defineProperty(navigator, 'mediaDevices', {value: undefined, writable: false, configurable: false}); } catch (e) {}
})();`

// gpcScript says, in every page and frame of a session that sends Global
// Privacy Control (browser.Start.GPC), that the person asks sites not to
// sell or share their data: navigator.globalPrivacyControl is true, as a
// property the page can't put back. It's a property Chromium doesn't have,
// carrying the person's own choice beside the header: it reports nothing
// about the browser, so it disguises nothing (TestTheWorkerOverridesNoBrowserValue
// allows this one form). The header that goes with it, Sec-GPC:
// 1, is set on each request as it goes on (proceed, and the worker's own
// asset fetches).
const gpcScript = `(() => {
	try { Object.defineProperty(navigator, 'globalPrivacyControl', {value: true, writable: false, configurable: false, enumerable: true}); } catch (e) {}
})();`

// docScript is the script every document and frame of the session runs
// before its own: no WebRTC, passwords remembered, and, with GPC, the page
// side of Global Privacy Control.
func (s *session) docScript() string {
	return docScriptFor(s.gpc)
}

func docScriptFor(gpc bool) string {
	src := noWebRTC + "\n" + rememberPasswords
	if gpc {
		src += "\n" + gpcScript
	}
	return src
}

// Options is how the worker runs its browsers.
type Options struct {
	// Chrome is the browser's path; empty, chromePath looks.
	Chrome string
	// AllowLocal lets tests run against a shop on loopback, and Map sends
	// a host:port there ("shop.example:443" to the shop's TLS server), the
	// browser taking the test certificate.
	AllowLocal bool
	Map        map[string]string
	// Resolve is the proxy's resolver; nil, the system's.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	Logger  *slog.Logger
	// NavigateWait bounds how long a page may take to load.
	NavigateWait time.Duration
	// Agent, when set, signs each session's requests and says who the
	// browser is (agent.go); nil, nothing is signed.
	Agent *Agent
	// RobotsWait bounds a robots.txt fetch; zero, 5 seconds (robotsWait).
	// A test of a slow site widens it.
	RobotsWait time.Duration
}

// Local is the worker in-process: planque's browser.Worker for tests, and
// what Server runs behind its API. Each session is a Chromium of its own
// with a proxy of its own, gone when the session closes. At most
// MaxSessions run at once (measured: about 400 MB for the first, 270 to
// 300 MB for each more, so three fit 2 GB with headroom); beyond it a
// start is refused with ErrBusy.
type Local struct {
	Options
	// MaxSessions bounds the sessions open at once; 0 is 3.
	MaxSessions int
	// PlainOnly runs no browser at all: only a plain session starts, and any
	// other is refused (ErrNoBrowser) before anything is launched. A worker
	// that serves plain reads alone has nothing in it a page could break out
	// of, so it serves any account's, one after another (Server.PlainOnly).
	PlainOnly bool

	mu   sync.Mutex
	open map[string]*session
	seq  int
	// ua is the browser's own User-Agent, read once for an agent.
	uaMu sync.Mutex
	ua   string
	// pace is each host's robots.txt and last page, kept across sessions
	// (agent.go, hostFor): one worker task spaces its pages on a host
	// whichever call they come from.
	paceMu    sync.Mutex
	pace      map[string]*hostRobots
	paceSwept time.Time
}

// ErrBusy: the worker runs its most sessions already.
var ErrBusy = browser.ErrWorkerBusy

// ErrNoBrowser is a start other than a plain one, refused by a worker that
// runs no browser (Local.PlainOnly).
var ErrNoBrowser = errors.New("this worker runs no browser: it serves plain reads alone")

func (l *Local) limit() int {
	if l.MaxSessions > 0 {
		return l.MaxSessions
	}
	return 3
}

// Resume is the open session with that id.
func (l *Local) Resume(_ context.Context, id string) (browser.Session, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.open[id]
	if !ok {
		return nil, errors.New("no such session")
	}
	return s, nil
}

// Open is how many sessions run now.
func (l *Local) Open() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.open)
}

func (l *Local) forget(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.open, id)
}

// Start begins a session: a proxy bound to the sites, a fresh browser
// behind it, downloads denied, and the kept cookies restored.
func (l *Local) Start(ctx context.Context, start browser.Start) (browser.Session, error) {
	if err := l.seedPace(ctx, start.Pace); err != nil {
		return nil, err
	}
	if start.Plain {
		return l.startPlain(start)
	}
	if l.PlainOnly {
		return nil, ErrNoBrowser
	}
	if start.Catalog {
		return nil, errors.New("a catalog read is a plain read")
	}
	return l.start(ctx, start)
}

// start launches a session.
func (l *Local) start(ctx context.Context, start browser.Start) (*session, error) {
	path, err := chromePath(l.Chrome)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	if l.open == nil {
		l.open = map[string]*session{}
	}
	if len(l.open) >= l.limit() {
		l.mu.Unlock()
		return nil, ErrBusy
	}
	l.seq++
	id := fmt.Sprintf("s%d_%s", l.seq, rand.Text())
	l.open[id] = nil // the slot is taken while the browser starts
	l.mu.Unlock()
	assets, err := pageHosts(start.PageHosts, start.Sites)
	if err != nil {
		l.forget(id)
		return nil, err
	}
	// The browser's proxy reaches the session's sites only, never a page
	// host: a page's asset from one is fetched by the worker itself
	// (assets.go), so nothing the browser sends reaches a page host.
	p := &Proxy{Sites: start.Sites, AllowLocal: l.AllowLocal, Map: l.Map, Logger: l.Logger}
	if l.Resolve != nil {
		p.Resolve = l.Resolve
	}
	addr, err := p.Start()
	if err != nil {
		l.forget(id)
		return nil, err
	}
	var extra []string
	ua := ""
	if l.Agent != nil {
		own, err := l.ownUserAgent(ctx, path)
		if err != nil {
			p.Close()
			l.forget(id)
			return nil, err
		}
		ua = l.Agent.userAgent(own)
		extra = append(extra, "--user-agent="+ua)
	}
	c, err := launch(context.Background(), path, addr, l.AllowLocal, extra...)
	if err != nil {
		p.Close()
		l.forget(id)
		return nil, err
	}
	s := &session{c: c, proxy: p, proxyAddr: addr, wait: l.NavigateWait, logger: l.Logger, id: id, owner: l, assets: assets, sites: start.Sites,
		agent: l.Agent, ua: ua, gpc: start.GPC}
	s.fence.init(start.Sites, assets, start.HoldSends)
	if len(assets) > 0 {
		if err := s.startAssetFetch(l); err != nil {
			s.end()
			return nil, err
		}
	}
	if s.wait == 0 {
		s.wait = 20 * time.Second
	}
	if err := s.attach(ctx, start.State, start.NoSignIn, start.Downloads); err != nil {
		s.end()
		return nil, err
	}
	l.mu.Lock()
	l.open[id] = s
	l.mu.Unlock()
	return s, nil
}

type session struct {
	id     string
	owner  *Local
	c      *chrome
	proxy  *Proxy
	target string
	sid    string
	wait   time.Duration
	closed bool
	logger *slog.Logger
	// dl holds the files the session's pages gave, when downloads are on.
	dl *downloads
	// blocked counts the requests the session failed.
	blocked atomic.Int64
	// assets are the session's page hosts (assets.go), and sites its sites:
	// a request to an asset host goes on only as a page's asset.
	assets []string
	sites  []string
	fetch  *assetFetch
	// held is the session's last covered picture (covers.go), for the
	// phone's watch: in memory only, gone when the session is.
	held atomic.Pointer[browser.Held]
	// agent signs the session's requests (agent.go), ua is the User-Agent
	// it launched with, and robots each host's robots.txt for the session.
	agent     *Agent
	ua        string
	proxyAddr string
	// gpc: the session's tabs send Global Privacy Control (browser.Start.GPC):
	// Sec-GPC: 1 on every request, and navigator.globalPrivacyControl in
	// every document (gpcScript).
	gpc           bool
	robotsMu      sync.Mutex
	robots        map[string]*hostRobots
	robotsHTTP    *http.Client
	robotsRefused atomic.Bool
	paceBusy      atomic.Bool
	// paceWait is the seconds a busy page's pause has left; paceClosed, a
	// site whose crawl-delay is longer than the agent honours.
	paceWait   atomic.Int64
	paceClosed atomic.Bool
	// docStatus is the status the main frame's document last answered;
	// hostChallenge and pathChallenge why the first request since its
	// navigation from a challenge host, and the first on a challenge path,
	// was a challenge (browser.ChallengeHost, browser.ChallengePath). With the
	// proxy's Challenge, they're how the page read says a site refused the
	// browser (refusedNow), in browser.RefusedOf's order.
	docStatus     atomic.Int64
	hostChallenge atomic.Value
	pathChallenge atomic.Value
	// images are the hosts the page's own frame loaded an image from since
	// its main document (imageHost), in load order, at most maxImageHosts.
	images imageHosts
	// callUntil is the running call's deadline (unix ns; 0 between calls):
	// the request handler measures a site's pause against it, so a pause the
	// call can't wait out is answered at once.
	callUntil atomic.Int64
	// tree is the structured read's isolated world, and a view act's fence
	// (tree.go).
	tree treeState
	// fence holds the session's sends (fence.go).
	fence sendFence
	// form holds a click that says what its form sends to that mark
	// (formhold.go).
	form formHold
	// fields is the act's read's forms and what its steps did to them
	// (formfields.go).
	fields formFields
	// holds is the send a step's page tried, kept paused for the person
	// (hold.go).
	holds holdState
	// rest is whether the session rests between two calls (rest.go).
	rest restTurn
}

// state is a session's storage state: its cookies, as the browser gives
// them. Nothing else of a site is kept.
type state struct {
	Cookies []json.RawMessage `json:"cookies"`
}

func (s *session) attach(ctx context.Context, kept []byte, noSignIn, allowDownloads bool) error {
	if allowDownloads {
		// Saved into the session's own profile, named by the browser's id
		// for each, never opened; deleted with the profile.
		if err := s.startDownloads(ctx); err != nil {
			return err
		}
	} else if err := s.c.call(ctx, "", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny"}, nil); err != nil {
		return err
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := s.c.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &created); err != nil {
		return err
	}
	s.target = created.TargetID
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := s.c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": s.target, "flatten": true}, &attached); err != nil {
		return err
	}
	s.sid = attached.SessionID
	s.c.handle(s.watchRefusals)
	s.c.handle(s.watchWritten)
	for _, m := range []string{"Page.enable", "Network.enable", "Runtime.enable"} {
		if err := s.c.call(ctx, s.sid, m, nil, nil); err != nil {
			return err
		}
	}
	if !allowDownloads {
		if err := s.c.call(ctx, s.sid, "Page.setDownloadBehavior", map[string]any{"behavior": "deny"}, nil); err != nil {
			return err
		}
	}
	// WebRTC's UDP goes around an HTTP proxy, and the browser's policy flag
	// alone still lets STUN checks out (measured): every document the
	// session loads, frames included, has WebRTC taken away before its
	// own script runs, as a property it can't put back.
	if err := s.c.call(ctx, s.sid, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": s.docScript()}, nil); err != nil {
		return err
	}
	if err := s.c.call(ctx, s.sid, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": messagesJS, "worldName": writtenWorld}, nil); err != nil {
		return err
	}
	// A cross-site frame is a target of its own under site isolation, and
	// the page's script doesn't run in it. Every child target (frames,
	// frames in frames, workers) is attached with its debugger paused, gets
	// the same script, and only then runs: no frame's script sees WebRTC.
	if len(s.assets) > 0 {
		if err := s.holdAssets(ctx); err != nil {
			return err
		}
	} else {
		// Every request is paused, to be held by the send fence (fence.go)
		// and, with an agent, signed as it goes on (agent.go). A service
		// worker's requests can't be paused, so none is registered.
		if err := s.c.call(ctx, s.sid, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": noServiceWorkerHere}, nil); err != nil {
			return err
		}
		if err := s.c.call(ctx, s.sid, "Network.setBypassServiceWorker", map[string]any{"bypass": true}, nil); err != nil {
			return err
		}
		s.c.handle(s.agentOnly)
		if err := s.c.call(ctx, s.sid, "Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": "*", "requestStage": "Request"}}}, nil); err != nil {
			return err
		}
	}
	s.c.handle(s.armChild)
	if err := s.c.call(ctx, s.sid, "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}, nil); err != nil {
		return err
	}
	if len(kept) > 0 {
		var st state
		if err := json.Unmarshal(kept, &st); err != nil {
			return errors.New("the kept state isn't the browser's")
		}
		if len(st.Cookies) > 0 {
			cookies := make([]map[string]any, 0, len(st.Cookies))
			for _, raw := range st.Cookies {
				var ck map[string]any
				if json.Unmarshal(raw, &ck) != nil {
					continue
				}
				// What setCookies takes: the cookie's own fields, not the
				// browser's bookkeeping of it.
				for _, k := range []string{"size", "session", "priority", "sameParty", "sourceScheme", "sourcePort", "partitionKey", "partitionKeyOpaque"} {
					delete(ck, k)
				}
				cookies = append(cookies, ck)
				if domain, _ := ck["domain"].(string); !noSignIn {
					s.c.signedIn(domain)
				}
			}
			if err := s.c.call(ctx, s.sid, "Network.setCookies", map[string]any{"cookies": cookies}, nil); err != nil {
				return fmt.Errorf("restore the sign-in: %w", err)
			}
		}
	}
	return nil
}

// cdpCaller is what armTarget drives: the browser, or a fake in a test.
type cdpCaller interface {
	call(ctx context.Context, session, method string, params any, out any) error
}

// attachedTarget is a Target.attachedToTarget event's part that matters.
type attachedTarget struct {
	SessionID  string `json:"sessionId"`
	TargetInfo struct {
		TargetID string `json:"targetId"`
		Type     string `json:"type"`
	} `json:"targetInfo"`
	WaitingForDebugger bool `json:"waitingForDebugger"`
}

// armChild takes WebRTC away from a target the browser attached (a
// cross-site frame, a worker) before its script runs, sets the same
// auto-attach on it for its own children, and lets it run.
func (s *session) armChild(m cdpMessage) {
	if m.Method != "Target.attachedToTarget" {
		return
	}
	var p attachedTarget
	if json.Unmarshal(m.Params, &p) != nil || p.SessionID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if len(s.assets) > 0 && !s.assetsTarget(ctx, p) {
		return
	}
	if len(s.assets) == 0 && !s.agentTarget(ctx, p) {
		return
	}
	armTarget(ctx, s.c, p, s.docScript(), s.log())
}

// armTarget arms one attached target and releases it, or, when a frame
// or page can't be armed, closes it instead: a target that would run with
// WebRTC never runs (fail closed). A worker has no Page domain; the script
// is for documents, and takes only once the domain is enabled on that
// target. The auto-attach applies to every kind.
func armTarget(ctx context.Context, c cdpCaller, p attachedTarget, script string, logger *slog.Logger) (released bool) {
	if p.TargetInfo.Type == "iframe" || p.TargetInfo.Type == "page" {
		err := c.call(ctx, p.SessionID, "Page.enable", nil, nil)
		if err == nil {
			err = c.call(ctx, p.SessionID, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": script}, nil)
		}
		if err != nil {
			logger.Warn("a frame couldn't be armed against WebRTC: closed, never run", slog.String("target", p.TargetInfo.TargetID), logerr.Err(err))
			if err := c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": p.TargetInfo.TargetID}, nil); err != nil {
				_ = c.call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": p.SessionID}, nil)
			}
			return false
		}
	}
	_ = c.call(ctx, p.SessionID, "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}, nil)
	if p.WaitingForDebugger {
		_ = c.call(ctx, p.SessionID, "Runtime.runIfWaitingForDebugger", nil, nil)
	}
	return true
}

func (s *session) log() *slog.Logger {
	if s.logger != nil {
		return s.logger
	}
	return slog.Default()
}

// Open navigates to u and returns the page once loaded.
func (s *session) Open(ctx context.Context, u string) (browser.Page, error) {
	if s.closed {
		return browser.Page{}, errors.New("the session is closed")
	}
	if s.rest.resting() {
		return browser.Page{}, browser.ErrResting
	}
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	ctx, cancel := context.WithTimeout(ctx, s.wait)
	defer cancel()
	defer s.during(ctx)()
	// A new act ends a held send that waits for the person: it's failed.
	s.dropOpenHold("a new act")
	s.fence.arm()
	s.c.opening()
	s.c.asked(u)
	s.clearAgentRefusal()
	if err := s.c.call(ctx, s.sid, "Page.navigate", map[string]any{"url": u}, &nav); err != nil {
		return browser.Page{}, err
	}
	if nav.ErrorText != "" {
		if err := s.agentRefusal(); err != nil {
			return browser.Page{}, err
		}
		return browser.Page{}, errors.New("the page couldn't be opened: " + navError(nav.ErrorText))
	}
	if err := s.ready(ctx); err != nil {
		return browser.Page{}, err
	}
	// The read keeps a new document's forms, as a held click compares them
	// (formfields.go).
	return s.readPage(ctx)
}

// navError is a browser's network error in words.
func navError(code string) string {
	switch {
	case strings.Contains(code, "TUNNEL_CONNECTION_FAILED"), strings.Contains(code, "PROXY_CONNECTION_FAILED"):
		return "refused by the browser's egress (not a public site, or not one of the connection's sites)"
	case strings.Contains(code, "NAME_NOT_RESOLVED"):
		return "the site couldn't be resolved"
	case strings.Contains(code, "ABORTED"):
		return "the page was abandoned"
	}
	return code
}

// settle waits for the document to be complete, retrying while the frame
// is navigating.
// agentRefusal is why the agent held a page back since the flags were last
// cleared, or nil: robots.txt refused it, the site asks for a longer pause
// than the agent keeps, or the site's pause outlasted the call (a
// PacedError with its seconds). Reading clears it.
func (s *session) agentRefusal() error {
	if s.robotsRefused.Swap(false) {
		return errors.New("the page couldn't be opened: the site's robots.txt doesn't allow this agent there")
	}
	if s.paceClosed.Swap(false) {
		return errors.New("the page couldn't be opened: the site's robots.txt asks for more than " + strconv.Itoa(int(s.agentMost()/time.Second)) + " seconds between pages, so it isn't open to this agent")
	}
	if s.paceBusy.Swap(false) {
		return &browser.PacedError{RetryAfter: int(max(s.paceWait.Swap(0), 1))}
	}
	return nil
}

// clearAgentRefusal forgets a held-back page from before this call.
func (s *session) clearAgentRefusal() {
	s.robotsRefused.Store(false)
	s.paceClosed.Store(false)
	s.paceBusy.Store(false)
	s.paceWait.Store(0)
}

// during records ctx's deadline as the running call's, until the returned
// func is called.
func (s *session) during(ctx context.Context) func() {
	if d, ok := ctx.Deadline(); ok {
		s.callUntil.Store(d.UnixNano())
	}
	return func() { s.callUntil.Store(0) }
}

func (s *session) settle(ctx context.Context) error {
	deadline := time.Now().Add(s.wait)
	for {
		var ev struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": "document.readyState", "returnByValue": true}, &ev)
		if err == nil && ev.Result.Value == "complete" {
			return nil
		}
		select {
		case <-s.c.done:
			// The browser ended: no retry brings the page back.
			return errors.New("the browser ended")
		default:
		}
		if time.Now().After(deadline) {
			if err != nil {
				return err
			}
			return errors.New("the page didn't finish loading")
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// page reads the page's facts with page.js.
func (s *session) page(ctx context.Context) (browser.Page, error) {
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": readJS, "returnByValue": true}, &ev)
		if err == nil && ev.Exception == nil {
			break
		}
		// The frame moved on under the script: read it again once settled.
		if err := s.ready(ctx); err != nil {
			return browser.Page{}, err
		}
	}
	if err != nil {
		return browser.Page{}, err
	}
	if ev.Exception != nil {
		return browser.Page{}, errors.New("the page couldn't be read: " + ev.Exception.Text)
	}
	var p browser.Page
	if err := json.Unmarshal([]byte(ev.Result.Value), &p); err != nil {
		return browser.Page{}, errors.New("the page couldn't be read")
	}
	// A control whose own words are a refused word or one that sends or
	// books submits, whatever its type (kiff/tafs vectors/browser-acts.json):
	// the read says so, as the owner's Chrome's does, so a step on it says
	// submits: true.
	for i := range p.Controls {
		p.Controls[i].Submits = browser.ControlSubmits(p.Controls[i])
	}
	// Whether the site refused the browser is the worker's own reading,
	// never what the page's script said.
	p.Refused = s.refusedNow(p)
	// The hosts that answered an image are the worker's own record too.
	p.ImageHosts = s.images.list()
	// A plain-http address is never a site's page: the proxy refused it, and the
	// browser shows a proxy's answer to an http request as the page itself, at
	// the address refused (a redirect to http://169.254.170.2/ read as a page).
	// It's refused as a refused https site is, so the taf is never told a page
	// opened there.
	if u, err := url.Parse(p.URL); err == nil && u.Scheme == "http" && !(s.proxy.AllowLocal && isLoopback(u.Hostname())) {
		return browser.Page{}, errors.New("the page couldn't be opened: " + navError("TUNNEL_CONNECTION_FAILED"))
	}
	// Masked at the source; masked again here, so no value of a secret
	// field leaves the worker whatever the script did. The product's raw
	// read and the image hosts go to planque as read: browse_product types
	// the one (browser.CheckProduct) and checks the other, and planque masks
	// every page it answers, which drops both (browser.Mask). Dropped here,
	// browse_product would never see a product. So does an address that the
	// mask changed, beside the masked one: planque keeps it, sealed, and a taf
	// that names the masked one opens that page again (masked_urls.go).
	m := browser.Mask(p, 0)
	browser.KeepAddresses(&m, p)
	s.confirmAddresses(ctx, &m)
	m.Wrote = s.pageWrote(ctx, m.At)
	m.Product, m.ImageHosts, m.Waiting, m.Short = p.Product, p.ImageHosts, s.c.waiting(), s.c.short()
	keepSends(&m, []byte(ev.Result.Value))
	for i := range m.Fields {
		// For planque too, which holds a request's quantities to it.
		m.Fields[i].Name = p.Fields[i].Name
	}
	return m, nil
}

// hasAddressesJS says of each address asked whether it's the document's own, or
// where one of its links goes. It runs in a world of its own, where nothing a
// page's script put in place of the browser's own functions stands.
const hasAddressesJS = `((asked) => {
  const has = new Set([location.href]);
  for (const a of Document.prototype.querySelectorAll.call(document, 'a[href]')) has.add(a.href);
  return asked.map(u => has.has(u));
})`

// confirmAddresses leaves on m only the real addresses (browser.Page.At) that
// the browser itself has for the tab's page. The page's read runs beside the
// page's own scripts, and what one of them says in the browser's place is never
// an address that planque keeps. One that can't be asked about isn't kept.
func (s *session) confirmAddresses(ctx context.Context, m *browser.Page) {
	var at []*string
	if m.At != "" {
		at = append(at, &m.At)
	}
	for i := range m.Links {
		if m.Links[i].At != "" {
			at = append(at, &m.Links[i].At)
		}
	}
	if len(at) == 0 {
		return
	}
	asked := make([]string, len(at))
	for i, u := range at {
		asked[i] = *u
	}
	var has []bool
	if arg, err := json.Marshal(asked); err == nil {
		if world, err := s.treeContext(ctx); err == nil {
			if said, err := s.treeEval(ctx, world, hasAddressesJS+"("+string(arg)+")"); err == nil {
				_ = json.Unmarshal(said, &has)
			}
		}
	}
	for i, u := range at {
		if len(has) != len(at) || !has[i] {
			*u = ""
		}
	}
}

// Do runs one step on the open page and returns the page after.
func (s *session) Do(ctx context.Context, step browser.Step) (browser.Page, error) {
	if s.closed {
		return browser.Page{}, errors.New("the session is closed")
	}
	if err := step.Check(); err != nil {
		return browser.Page{}, err
	}
	if s.rest.resting() {
		return browser.Page{}, browser.ErrResting
	}
	ctx, cancel := context.WithTimeout(ctx, s.wait)
	defer cancel()
	defer s.during(ctx)()
	s.dropOpenHold("a new act")
	// The step's sends are held (fence.go), and so is a WebSocket it opens,
	// which no pause sees. A send kept for the person (hold.go) ends the
	// step's wait for its page at once: the page waits on it.
	s.tree.sockets.Do(func() { s.c.handle(s.watchSockets) })
	waitCtx, cut := context.WithCancel(ctx)
	defer cut()
	s.c.acted()
	heldSend := s.fence.step(cut)
	defer heldSend()
	// What the step types is kept before it's typed: a page can send it as
	// each key goes in (typed.go). A page whose site can't be read has nowhere
	// to hold it to, so it isn't typed there either.
	if step.Fill != "" && step.Value != "" && !step.TypedFree {
		if page, _ := s.c.untouched(s.target); page == nil || !s.fence.typedOn(step.Value, sendOrigin(page)) {
			return browser.Page{}, &browser.StepRefusedError{Code: browser.CodeBrowserDown}
		}
	}
	// A step that ends in an error after its page tried to send answers
	// what was held: that's what the step did.
	fail := func(err error) (browser.Page, error) {
		if held := heldSend(); held != nil {
			s.clearAgentRefusal()
			return browser.Page{}, held
		}
		return browser.Page{}, err
	}
	// A click that says what its form sends is held to it (formhold.go):
	// at the request, and in the page at the submit. A form step anything
	// but a click, or a mark the session's sites don't take, runs nothing.
	var mark browser.FormMark
	guard := "" // the submit guard's state in the page (guardStopped)
	if len(step.Form) > 0 {
		var ok bool
		if mark, ok = browser.SaidForm(step.Form); !ok || step.Click == "" {
			return browser.Page{}, &browser.StepRefusedError{Code: browser.CodeFormMismatch}
		}
		if u, err := url.Parse(mark.Origin()); err != nil || len(s.sites) > 0 && !listed(formHost(u), s.sites) {
			return browser.Page{}, &browser.StepRefusedError{Code: browser.CodeSiteNotListed}
		}
		// The exact request the read's form would send, with only this act's
		// typed words and choices: anything else is refused here, before the
		// click (formfields.go). One that says its host alone is held to that:
		// what's in it isn't read here either.
		var form armedForm
		var err error
		said := mark
		if !mark.HostOnly() {
			form, err = s.armForm(ctx, step.Click, mark.Method, nil)
		} else if step.Yes != nil {
			// Its person approved it. Where the yes can stand for all that the
			// form sends, it's held to that very request, as one that names its
			// fields is; where it can't, to its site, and the fence keeps the send.
			if own, err := s.armForm(ctx, step.Click, "post", wrote(step.Yes, s.fields.touched)); err == nil {
				opens, unsaid := opensOwn(mark, own)
				if len(unsaid) > 0 {
					return browser.Page{}, &browser.StepRefusedError{Code: browser.CodeFormUnsaid, Refs: unsaid}
				}
				if opens {
					to, _, _ := strings.Cut(own.To, "?")
					form, mark = own, browser.FormMark{Method: "post", Action: to}
				}
			}
		}
		if err != nil || !s.form.arm(mark) {
			return browser.Page{}, &browser.StepRefusedError{Code: browser.CodeFormMismatch}
		}
		if said.HostOnly() {
			if page, _ := s.c.untouched(s.target); page != nil {
				s.fence.sendsTo(said.Host, sendOrigin(page))
			}
		}
		if !mark.HostOnly() {
			yes := said.HostOnly() || yesOpens(step.Yes, mark, form, s.fields.touched)
			s.form.expect(form, yes)
			if yes {
				s.fence.uncut()
			}
		}
		defer s.form.end()
		var armed struct {
			Result struct {
				ID string `json:"objectId"`
			} `json:"result"`
		}
		if err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": formGuardJS(said)}, &armed); err != nil || armed.Result.ID == "" {
			return browser.Page{}, &browser.StepRefusedError{Code: browser.CodeFormMismatch}
		}
		guard = armed.Result.ID
	}
	arg, _ := json.Marshal(step)
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	s.prepareHold(ctx)
	s.typedHere(step)
	if step.Select == "" && step.Click == "" {
		s.c.typed()
	}
	before := s.c.eventsSeen()
	s.clearAgentRefusal()
	if err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": "(" + strings.TrimSpace(stepJS) + ")(" + string(arg) + ")", "returnByValue": true, "awaitPromise": true}, &ev); err != nil {
		return fail(err)
	}
	if ev.Exception != nil {
		return fail(errors.New("the step failed: " + ev.Exception.Text))
	}
	switch ev.Result.Value {
	case "ok":
	case "ref_unknown":
		return browser.Page{}, errors.New("the page has no element " + step.Ref())
	case browser.CodeNotVisible:
		return fail(browser.StepRefusal(browser.CodeNotVisible, ""))
	default:
		// A consent wall carries the banner's name after its code: masked
		// and cut here, and again in planque.
		if name, ok := strings.CutPrefix(ev.Result.Value, browser.CodeConsentWall+"\n"); ok {
			return fail(browser.StepRefusal(browser.CodeConsentWall, name))
		}
		return fail(errors.New("the step failed: " + ev.Result.Value))
	}
	// What the step did to a kept form's fields (formfields.go).
	s.stepTouched(ctx, step)
	// A step may have started a download whose first event hasn't come:
	// Downloads waits a moment for it (download.go).
	s.dl.stepped()
	// A click may start a navigation: give it a moment to begin, then
	// wait for the document to be complete.
	if step.Click != "" {
		navCtx, cancelWait := context.WithTimeout(waitCtx, 400*time.Millisecond)
		_, _, _ = s.c.waitEvent(navCtx, s.sid, "Page.frameStartedNavigating", before)
		cancelWait()
	}
	// What the click set off once its page was complete (a read, then a post)
	// still meets the step's watch, and is on the page that's read.
	if err := s.ready(waitCtx); err != nil {
		return fail(err)
	}
	// The step's page tried to send: nothing left the browser, and the step
	// says what was held.
	if held := heldSend(); held != nil {
		// Beside a form that went on its person's yes, what else the page
		// tried to send was failed, and the step's answer is the form's. A
		// WebSocket isn't held, so it's said as ever.
		if _, answered := s.form.yesWent(); !answered || held.Method == "WEBSOCKET" {
			s.clearAgentRefusal()
			return browser.Page{}, held
		}
		s.dropOpenHold("its step's form went")
	}
	// A click held to its form's mark. Unsent only where the hold itself
	// stopped the form's page loads: a dialog mark's, a first page request
	// of the tab's that wasn't the mark's, or a frame's page load before the
	// mark's request went (every frame's is failed until then, so nothing
	// went into a frame either). A click that made no page load at all may
	// still have a script's look on its way, and a request that went and whose page then tried another host
	// than the form's was sent, and not as said: neither outcome is one
	// planque can vouch for, and neither is said as unsent.
	if len(step.Form) > 0 {
		went, off, frameOff := s.form.end()
		switch {
		case (off || frameOff) && (mark.Method == "dialog" || !went):
			s.clearAgentRefusal()
			return browser.Page{}, &browser.StepRefusedError{Code: browser.CodeFormMismatch}
		case off, frameOff && mark.HostOnly():
			s.clearAgentRefusal()
			return browser.Page{}, errFormLeft
		case mark.Method != "dialog" && !went && (!mark.HostOnly() || s.guardStopped(ctx, guard)):
			s.clearAgentRefusal()
			return browser.Page{}, errFormUnseen
		}
	}
	// A page the step navigated to that robots.txt or the site's spacing
	// held back is said as Open says it: a pause is a PacedError.
	if err := s.agentRefusal(); err != nil {
		return browser.Page{}, err
	}
	return s.readPage(ctx)
}

// guardStopped says whether the submit guard whose state is guard stopped a
// submit (page.js formWant). A page that has gone since has none to say: the
// tab then made a page request, and the hold answers for that one.
func (s *session) guardStopped(ctx context.Context, guard string) bool {
	var stopped struct {
		Result struct {
			Value bool `json:"value"`
		} `json:"result"`
	}
	err := s.c.call(ctx, s.sid, "Runtime.callFunctionOn", map[string]any{"objectId": guard, "functionDeclaration": "function() { return this.stopped === true }", "returnByValue": true}, &stopped)
	return err == nil && stopped.Result.Value
}

// errFormLeft: a click's form was sent as its mark says, and its page then
// tried another host than the form's, which was stopped (formhold.go).
var errFormLeft = errors.New(browser.CodeFormMismatch + ": the form was sent, and its page then tried another host than the form's")

// errFormUnseen: a click held to a get or post mark made no page load, in
// the tab or a frame, so the hold saw no request of the form's; what the
// click sent, if anything, isn't one planque can say (formhold.go).
var errFormUnseen = errors.New(browser.CodeFormMismatch + ": the click made no page request of the form's, so what it sent can't be said")

// Look is the page as it is now, read without acting (browser.Looker). A
// page still loading isn't read: its next page may not be the one shown,
// so the caller sends nothing until it settles.
func (s *session) Look(ctx context.Context) (browser.Page, error) {
	if s.closed {
		return browser.Page{}, errors.New("the session is closed")
	}
	// A form's post held for the person holds its page mid-navigation, and
	// the browser answers no read of it until then: said at once, never
	// waited out.
	if s.holdingNavigation() {
		return browser.Page{}, browser.ErrHeldNavigation
	}
	ctx, cancel := context.WithTimeout(ctx, s.wait)
	defer cancel()
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": "document.readyState", "returnByValue": true}, &ev); err != nil {
		return browser.Page{}, err
	}
	if ev.Result.Value != "complete" {
		return browser.Page{}, errors.New("the page is still loading")
	}
	// The read keeps a new document's forms, as a held click compares them
	// (formfields.go).
	return s.readPage(ctx)
}

// Screenshot is the page as shown, PNG.
func (s *session) Screenshot(ctx context.Context) ([]byte, error) {
	if s.closed {
		return nil, errors.New("the session is closed")
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := s.c.call(ctx, s.sid, "Page.captureScreenshot", map[string]any{"format": "png"}, &shot); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(shot.Data)
}

// Close returns the session's cookies as its state and ends the browser.
func (s *session) Close(ctx context.Context) ([]byte, error) {
	if s.closed {
		return nil, errors.New("the session is closed")
	}
	// A held send still paused is failed before the browser ends.
	s.dropOpenHold("the session ended")
	raw, err := s.readState(ctx)
	s.end()
	return raw, err
}

// readState is the session's state as the next session of its grant starts
// from it.
func (s *session) readState(ctx context.Context) ([]byte, error) {
	var got struct {
		Cookies []json.RawMessage `json:"cookies"`
	}
	if err := s.c.call(ctx, s.sid, "Network.getAllCookies", nil, &got); err != nil {
		return nil, err
	}
	return json.Marshal(state{Cookies: got.Cookies})
}

func (s *session) end() {
	s.closed = true
	s.c.stop()
	s.proxy.Close()
	if s.fetch != nil {
		s.fetch.close()
	}
	if s.robotsHTTP != nil {
		s.robotsHTTP.CloseIdleConnections()
	}
	if s.owner != nil {
		s.owner.forget(s.id)
	}
}

func (s *session) ID() string { return s.id }

// Frame is the page as shown, JPEG, for the live view: smaller than a
// screenshot, taken often.
func (s *session) Frame(ctx context.Context) ([]byte, error) {
	if s.closed {
		return nil, errors.New("the session is closed")
	}
	var shot struct {
		Data string `json:"data"`
	}
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		// A frame during a navigation fails; the next moment it doesn't.
		if err = s.c.call(ctx, s.sid, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 60}, &shot); err == nil {
			break
		}
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(shot.Data)
}

// Input is the owner's act in the live view, sent to the browser as the
// device events it would get from a person: nothing of the page is read.
func (s *session) Input(ctx context.Context, in browser.Input) error {
	if s.closed {
		return errors.New("the session is closed")
	}
	if err := in.Check(); err != nil {
		return err
	}
	// A held send's view takes scrolling only (hold.go): nothing the person
	// does there reaches the page, and nothing opens the fence.
	if s.holdOpen() && in.Kind != "scroll" {
		return errHeldInput
	}
	// What the owner does in the live view is theirs: the send fence stands
	// aside for a moment after each tap, key, text or address (fence.go). A
	// scroll moves the page and sends nothing of the owner's, so it leaves
	// the fence armed.
	if in.Kind != "scroll" {
		s.fence.disarm()
		s.c.acted()
		s.c.typed()
		s.holds.mu.Lock()
		s.holds.byHand = true
		s.holds.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	switch in.Kind {
	case "tap":
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			if err := s.c.call(ctx, s.sid, "Input.dispatchMouseEvent", map[string]any{"type": kind, "x": in.X, "y": in.Y, "button": "left", "clickCount": 1}, nil); err != nil {
				return err
			}
		}
	case "type":
		return s.c.call(ctx, s.sid, "Input.insertText", map[string]any{"text": in.Text}, nil)
	case "key":
		code := map[string]int{"Enter": 13, "Backspace": 8, "Tab": 9}[in.Key]
		for _, kind := range []string{"keyDown", "keyUp"} {
			params := map[string]any{"type": kind, "key": in.Key, "code": in.Key, "windowsVirtualKeyCode": code, "nativeVirtualKeyCode": code}
			if in.Key == "Enter" && kind == "keyDown" {
				params["text"] = "\r"
			}
			if err := s.c.call(ctx, s.sid, "Input.dispatchKeyEvent", params, nil); err != nil {
				return err
			}
		}
	case "scroll":
		return s.c.call(ctx, s.sid, "Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": in.X, "y": in.Y, "deltaX": 0, "deltaY": in.DeltaY}, nil)
	case "go":
		var nav struct {
			ErrorText string `json:"errorText"`
		}
		if err := s.c.call(ctx, s.sid, "Page.navigate", map[string]any{"url": in.URL}, &nav); err != nil {
			return err
		}
		if nav.ErrorText != "" {
			return errors.New("the page couldn't be opened: " + navError(nav.ErrorText))
		}
		// Settled before the next frame, so the frame is the page asked for.
		return s.settle(ctx)
	}
	return nil
}

// watchRefusals keeps what says a site refused the browser: the main
// frame's document status, and a request that is a challenge by its path (a
// site's own Cloudflare challenge, Google's reCAPTCHA). A new main document
// starts clean, the proxy's challenge included.
func (s *session) watchRefusals(m cdpMessage) {
	if m.SessionID != s.sid {
		return
	}
	switch m.Method {
	case "Network.requestWillBeSent":
		var p struct {
			Type    string `json:"type"`
			FrameID string `json:"frameId"`
			Request struct {
				URL string `json:"url"`
			} `json:"request"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			return
		}
		if p.Type == "Document" && p.FrameID == s.target {
			s.docStatus.Store(0)
			s.hostChallenge.Store("")
			s.pathChallenge.Store("")
			s.images.reset()
			s.proxy.ResetChallenge()
		}
		// The first of each names it (browser.RefusedOf): a later one doesn't
		// change what the page already said.
		if u, err := url.Parse(p.Request.URL); err == nil {
			if why := browser.ChallengeHost(u.Hostname()); why != "" && u.Host != "" {
				firstChallenge(&s.hostChallenge, why)
			}
		}
		if why := browser.ChallengePath(p.Request.URL); why != "" {
			firstChallenge(&s.pathChallenge, why)
		}
	case "Network.responseReceived":
		var p struct {
			Type     string `json:"type"`
			FrameID  string `json:"frameId"`
			Response struct {
				URL      string `json:"url"`
				Status   int64  `json:"status"`
				MimeType string `json:"mimeType"`
			} `json:"response"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			return
		}
		if p.Type == "Document" && p.FrameID == s.target {
			s.docStatus.Store(p.Response.Status)
		}
		// Only the page's own frame: a frame's images are an ad's or a
		// widget's, never the product's.
		if p.Type == "Image" && p.FrameID == s.target {
			if h := imageHost(p.Response.URL, p.Response.Status, p.Response.MimeType); h != "" {
				s.images.add(h)
			}
		}
	}
}

// firstChallenge keeps why in v unless v already holds one.
func firstChallenge(v *atomic.Value, why string) {
	if cur, _ := v.Load().(string); cur == "" {
		v.Store(why)
	}
}

// refusedNow is why the site refused the browser on page p, or "", in
// browser.RefusedOf's order (kiff/tafs vectors/page-refused.json): the first
// challenge host it loaded (as the page asked for it, else as the proxy
// refused it), the first challenge path, a 401, 403 or 429 to the page
// itself, or a page that answered 2xx with nothing on it.
func (s *session) refusedNow(p browser.Page) string {
	if why, _ := s.hostChallenge.Load().(string); why != "" {
		return why
	}
	if why := s.proxy.Challenge(); why != "" {
		return why
	}
	if why, _ := s.pathChallenge.Load().(string); why != "" {
		return why
	}
	status := s.docStatus.Load()
	if browser.DeniedStatus(int(status)) {
		return browser.RefusedDenied
	}
	if status >= 200 && status < 300 && p.Empty() {
		return browser.RefusedEmpty
	}
	return ""
}
