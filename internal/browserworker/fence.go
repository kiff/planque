package browserworker

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// The send fence. A session's page sends nothing the worker can't vouch for:
// every request that isn't a GET or HEAD, or that carries a body, is failed
// in the pause, before it leaves the browser. It's judged by what it is (its
// method, its body, where it goes), never by a label, a path word or an id
// on the page. Whatever started it (a form, a handler's fetch, a beacon, a
// redirect that keeps the method, a frame's or a worker's request) passes the
// same pause, so a route the fence doesn't know is held too.
//
//   - A reviewed row (browser.Start.Submits) lets through exactly its method
//     to its origin and path, and the browser's preflight for it; a neighbour
//     path, another method or another origin is held.
//   - The fence is armed from the session's start and stays armed between
//     acts, so a send a page puts off (a timer, a retry) is held too. The
//     owner's own act in the live view (Input) opens it for ownerSends, from
//     each of their inputs: what the owner does there is theirs (a sign-in's
//     post above all). It closes again by itself once they stop, so a view
//     that ends (Done, put off, or lapsed while the session lingers) leaves
//     it armed, and the session's next act arms it at once.
//   - A step (Do) waits for its page to go quiet, then answers what it tried
//     to send to the session's sites, page hosts or a payment host:
//     held_send, with its method and origin. A send anywhere else is failed
//     quietly: the browser's proxy reaches no other host, so it couldn't
//     have left. A WebSocket opened during a step, and a reviewed send let
//     through alongside a held one, mean the step may have sent something,
//     so its answer says so (HeldSendError.Stopped is false).
//   - The limit: a WebSocket isn't held. No pause sees its handshake, so it
//     is seen once the browser creates it, and the step that opened it ends
//     as one that may have sent (planque answers it unknown), never as held.
type sendFence struct {
	// on is set by init and every act: a fence never set up holds nothing.
	on atomic.Bool
	// openUntil is when the owner's last input stops letting sends through
	// (unix ns); 0 once an act arms the fence.
	openUntil atomic.Int64
	acting    atomic.Bool
	// last is when the session's page last asked for anything (unix ns),
	// for a step's quiet wait.
	last   atomic.Int64
	mu     sync.Mutex
	held   *browser.HeldSendError
	passed bool // a reviewed send went during the step
	rows   []browser.SubmitRow
	hosts  []string // the sites and page hosts a held send fails a step for
	// anyHost is a session with no sites: its proxy reaches any public
	// host, so a send to any host fails a step.
	anyHost bool
	// holding: the session keeps a step's first held send to its sites
	// paused for the person (hold.go). sites are those sites.
	holding bool
	sites   []string
	// deciding is open while the step's first held send is being judged
	// for a hold: the step's answer waits for it (hold.go).
	deciding chan struct{}
	// cut ends a step's wait for its page once it has a held send, when
	// the session holds sends: the page waits on that request, so it won't
	// go quiet.
	cut func()
}

// init arms a session's fence, with its reviewed rows made exact
// (normalRow) and the hosts a held send fails a step for: its sites (all
// hosts when it has none, as its proxy allows), its page hosts and the
// payment hosts.
func (f *sendFence) init(rows []browser.SubmitRow, sites, pageHosts []string, holding bool) {
	f.holding, f.sites = holding, sites
	for _, r := range rows {
		if n, ok := normalRow(r); ok {
			f.rows = append(f.rows, n)
		}
	}
	f.anyHost = len(sites) == 0
	f.hosts = append(append(f.hosts, sites...), pageHosts...)
	f.arm()
}

// normalRow is a row as a request is compared with it: the method upper
// case, the origin as sendOrigin gives a URL's, the path escaped. One whose
// origin isn't a scheme and host only, or whose path isn't absolute, lets
// nothing through.
func normalRow(r browser.SubmitRow) (browser.SubmitRow, bool) {
	u, err := url.Parse(r.Origin)
	if err != nil || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return browser.SubmitRow{}, false
	}
	p, err := url.Parse(r.Path)
	if err != nil || !strings.HasPrefix(r.Path, "/") || p.Host != "" || p.RawQuery != "" || p.Fragment != "" {
		return browser.SubmitRow{}, false
	}
	return browser.SubmitRow{Method: strings.ToUpper(r.Method), Origin: sendOrigin(u), Path: p.EscapedPath()}, true
}

// sendOrigin is a URL's scheme and host, lower case, without the scheme's
// default port.
func sendOrigin(u *url.URL) string {
	scheme, host, port := strings.ToLower(u.Scheme), strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") || (scheme == "wss" && port == "443") || (scheme == "ws" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host
}

// ownerSends is how long after the owner's input in the live view the page
// may send: what a tap, a key or typing sets off leaves at once, and a page
// left alone is fenced again.
var ownerSends = 30 * time.Second

// arm is called by every act (Open, Do, View) before it runs.
func (f *sendFence) arm() {
	f.openUntil.Store(0)
	f.on.Store(true)
}

// disarm is the owner's act in the live view: it opens the fence for
// ownerSends from now.
func (f *sendFence) disarm() { f.openUntil.Store(time.Now().Add(ownerSends).UnixNano()) }

// armed says whether the fence holds sends now.
func (f *sendFence) armed() bool {
	if !f.on.Load() {
		return false
	}
	until := f.openUntil.Load()
	return until == 0 || time.Now().UnixNano() >= until
}

// seen notes that the page asked for something now.
func (f *sendFence) seen() { f.last.Store(time.Now().UnixNano()) }

// step starts a step's watch; the function it returns ends it and gives
// what the step tried to send, or nil.
// cut, when the session holds sends, ends the step's wait for its page as
// soon as it has a held send.
func (f *sendFence) step(cut func()) func() *browser.HeldSendError {
	f.arm()
	f.mu.Lock()
	f.held, f.passed, f.deciding, f.cut = nil, false, nil, cut
	f.mu.Unlock()
	f.acting.Store(true)
	return func() *browser.HeldSendError {
		// The step ends under the fence's lock, as note starts under it: a send
		// noted before this is the step's, and one after isn't (note sees the
		// step over and answers nil, so it's failed, never kept unsaid).
		f.mu.Lock()
		defer f.mu.Unlock()
		f.acting.Store(false)
		// A hold being judged is part of the step's answer: wait for its
		// decision, so the answer names the hold it kept.
		end := time.Now().Add(holdDecideMost)
		for f.deciding != nil && time.Now().Before(end) {
			d := f.deciding
			f.mu.Unlock()
			select {
			case <-d:
			case <-time.After(time.Until(end)):
			}
			f.mu.Lock()
		}
		h := f.held
		if h != nil {
			h.Passed = h.Passed || f.passed
		}
		f.held, f.passed, f.deciding, f.cut = nil, false, nil, nil
		return h
	}
}

// decided ends a hold's judging (hold.go), with what it decided written
// into h under the fence's lock.
func (f *sendFence) decided(h *browser.HeldSendError, hold, digest, unshown string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h.Hold, h.Digest, h.Unshown = hold, digest, unshown
	if f.deciding != nil {
		close(f.deciding)
		f.deciding = nil
	}
}

// quiet waits, within a step, until the page has asked for nothing for
// still, or for at most most: what a click sets off after its page settles
// (a token read, then the post) still meets the step's watch.
func (f *sendFence) quiet(ctx context.Context, still, most time.Duration) {
	end := time.Now().Add(most)
	for {
		left := still - time.Since(time.Unix(0, f.last.Load()))
		if left <= 0 || !time.Now().Before(end) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(min(left, time.Until(end))):
		}
	}
}

// note records what a step's page did that its answer must say: the first
// send held to a host the step answers for, or a WebSocket it opened (which
// replaces a held request: the step may have sent through it), and whether a
// reviewed send went (passed).
//
// It answers the step's held send when this request is its first, to a
// site of a session that holds sends, and starts judging it for a hold
// (deciding): the caller must end that with decided.
func (f *sendFence) note(method, origin string, passed bool, holdable bool) *browser.HeldSendError {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Read under the lock the step's end takes: a step that ended answers
	// nothing more.
	if !f.acting.Load() {
		return nil
	}
	switch {
	case passed:
		f.passed = true
	case method == "WEBSOCKET" && (f.held == nil || f.held.Method != "WEBSOCKET"):
		f.held = &browser.HeldSendError{Method: method, Origin: origin}
	case f.held == nil:
		f.held = &browser.HeldSendError{Method: method, Origin: origin}
		if f.holding && holdable {
			f.deciding = make(chan struct{})
			if f.cut != nil {
				f.cut()
			}
			return f.held
		}
	}
	return nil
}

// blocks says whether the fence holds a request: true for a send no
// reviewed row lets through, while the fence is armed.
func (f *sendFence) blocks(method, raw string, hasBody bool, headers map[string]string) bool {
	block, _ := f.check(method, raw, hasBody, headers, false)
	return block
}

// check is blocks, with the step's held send when this request is the one
// the step answers for and it may be held for the person (holdable, of a
// handler that can keep it paused): the caller judges it and calls decided.
func (f *sendFence) check(method, raw string, hasBody bool, headers map[string]string, holdable bool) (bool, *browser.HeldSendError) {
	if !f.armed() {
		return false, nil
	}
	method = strings.ToUpper(method)
	if (method == "GET" || method == "HEAD") && !hasBody {
		return false, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		// Not a site's address (data:, blob:): nothing it carries can leave.
		return true, nil
	}
	origin, path := sendOrigin(u), u.EscapedPath()
	if path == "" {
		path = "/"
	}
	// The browser's preflight for a reviewed cross-origin send asks for the
	// row's method at the row's address.
	asked := ""
	if method == "OPTIONS" {
		for k, v := range headers {
			if strings.EqualFold(k, "Access-Control-Request-Method") {
				asked = strings.ToUpper(strings.TrimSpace(v))
			}
		}
	}
	for _, r := range f.rows {
		if r.Origin == origin && r.Path == path && (r.Method == method || asked != "" && r.Method == asked) {
			if r.Method == method {
				f.note(method, origin, true, false)
			}
			return false, nil
		}
	}
	if host := strings.TrimSuffix(strings.ToLower(u.Hostname()), "."); f.anyHost || listed(host, f.hosts) || listed(host, paymentHosts) {
		// Only a send to one of the session's own sites, never a payment
		// host's, and never a browser's preflight (it isn't the send), is
		// kept for the person.
		holdable = holdable && method != "OPTIONS" && listed(host, f.sites) && !listed(host, paymentHosts)
		return true, f.note(method, origin, false, holdable)
	}
	return true, nil
}

// socket is a WebSocket the session's page or a worker of it opened: seen
// only once it's open, so the step may have sent through it.
func (f *sendFence) socket(raw string) {
	origin := "an address that isn't a site's"
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		origin = sendOrigin(u)
	}
	f.note("WEBSOCKET", origin, false, false)
}
