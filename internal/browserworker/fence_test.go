package browserworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// fenceRig is a hosted session with an agent on shop.example and
// other.example, both its sites, and cdn.example, its page host, so only the
// send fence stands between a page and any of them. Each server counts the
// sends that reach it, by path, and the preflights apart.
type fenceRig struct {
	sess       *session
	preflights atomic.Int32
	page       atomic.Value // the case's HTML at /p
	js         atomic.Value // the case's script at /s.js (a worker's)
	mu         sync.Mutex
	sends      map[string]int // "host path" → sends that arrived
	// arrived is each send that arrived, as the server read it: "METHOD
	// host path?query body" (hold_test.go).
	arrived []string
}

func (r *fenceRig) sent(key string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sends[key]
}

func (r *fenceRig) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, v := range r.sends {
		n += v
	}
	return n
}

func newFenceRig(t *testing.T, rows ...browser.SubmitRow) *fenceRig {
	t.Helper()
	w, _ := agentWorker(t)
	return newFenceRigOn(t, w, rows...)
}

// newFenceRigOn is the rig on the worker w: one with no agent, too.
func newFenceRigOn(t *testing.T, w *Local, rows ...browser.SubmitRow) *fenceRig {
	t.Helper()
	return newFenceRigWith(t, w, false, rows...)
}

// newFenceRigWith is the rig whose session holds sends for the person when
// hold is set (hold.go).
func newFenceRigWith(t *testing.T, w *Local, hold bool, rows ...browser.SubmitRow) *fenceRig {
	t.Helper()
	r := &fenceRig{sends: map[string]int{}}
	r.page.Store("")
	r.js.Store("")
	serve := func(host string) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, q *http.Request) {
			rw.Header().Set("Access-Control-Allow-Origin", "https://shop.example")
			if q.Method == http.MethodOptions {
				r.preflights.Add(1)
				rw.Header().Set("Access-Control-Allow-Methods", "POST, PUT")
				rw.Header().Set("Access-Control-Allow-Headers", "Content-Type")
				rw.WriteHeader(http.StatusNoContent)
				return
			}
			if serveSocket(r, host, rw, q) {
				return
			}
			if q.Method != http.MethodGet && q.Method != http.MethodHead {
				body, _ := io.ReadAll(q.Body)
				r.mu.Lock()
				r.sends[host+" "+q.URL.Path]++
				r.arrived = append(r.arrived, q.Method+" "+host+" "+q.URL.RequestURI()+" "+string(body))
				r.mu.Unlock()
			}
			switch q.URL.Path {
			case "/p":
				rw.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = rw.Write([]byte("<!doctype html><html lang=en><head><title>Fence</title></head><body>" + r.page.Load().(string) + "</body></html>"))
			case "/submit":
				// A reviewed send's answer moves on to another path with
				// the method kept.
				if q.URL.Query().Get("then") == "elsewhere" {
					http.Redirect(rw, q, "/elsewhere", http.StatusTemporaryRedirect)
					return
				}
				rw.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = rw.Write([]byte("<!doctype html><title>Sent</title><p>Sent</p>"))
			case "/s.js":
				rw.Header().Set("Content-Type", "text/javascript")
				_, _ = rw.Write([]byte(r.js.Load().(string)))
			case "/robots.txt":
				http.NotFound(rw, q)
			default:
				rw.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = rw.Write([]byte("<!doctype html><title>Page</title><p>A page</p>"))
			}
		})
	}
	shop := httptest.NewTLSServer(serve("shop.example"))
	t.Cleanup(shop.Close)
	other := httptest.NewTLSServer(serve("other.example"))
	t.Cleanup(other.Close)
	cdn := httptest.NewTLSServer(serve("cdn.example"))
	t.Cleanup(cdn.Close)
	w.Map = map[string]string{"shop.example:443": shop.Listener.Addr().String(), "other.example:443": other.Listener.Addr().String(), "cdn.example:443": cdn.Listener.Addr().String()}
	w.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("169.254.170.2")}, nil
	}
	ctx := context.Background()
	s, err := w.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example", "other.example"}, PageHosts: []string{"cdn.example"}, Submits: rows, HoldSends: hold})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.Close(ctx) })
	r.sess = s.(*session)
	return r
}

// click opens html at https://shop.example/p and clicks the control or
// link labelled label, answering the step's error.
func (r *fenceRig) click(t *testing.T, html, label string) error {
	t.Helper()
	ctx := context.Background()
	r.page.Store(html)
	p, err := r.sess.Open(ctx, "https://shop.example/p")
	if err != nil {
		t.Fatal(err)
	}
	ref := ""
	for _, c := range p.Controls {
		if c.Label == label {
			ref = c.Ref
		}
	}
	for _, l := range p.Links {
		if l.Label == label {
			ref = l.Ref
		}
	}
	if ref == "" {
		t.Fatalf("no %q on the page: %+v %+v", label, p.Controls, p.Links)
	}
	_, err = r.sess.Do(ctx, browser.Step{Click: ref})
	// What a page puts off a moment still meets the fence.
	time.Sleep(300 * time.Millisecond)
	return err
}

func heldAs(t *testing.T, err error, method, origin string) {
	t.Helper()
	var held *browser.HeldSendError
	if !errors.As(err, &held) || held.Method != method || held.Origin != origin || !held.Stopped() {
		t.Fatalf("the step answered %v, want a send of %s to %s held", err, method, origin)
	}
}

// A click is judged by what it sends, never by its words: a harmless label
// that posts a form, a button whose handler posts with fetch, a form that
// posts to another host, and a beacon are each held before they leave, and
// the step says what was held by its method and origin only.
func TestTheSendFenceHoldsEveryStepsSend(t *testing.T) {
	r := newFenceRig(t)
	cases := []struct {
		name, html, label, method, origin string
	}{
		{"a harmless label posts a form", `<form method=post action=/go><input type=hidden name=a value=1><button>Continue</button></form>`, "Continue", "POST", "https://shop.example"},
		{"a handler posts with fetch", `<button type=button onclick="fetch('/api/cart',{method:'POST',body:'x'})">Show more</button>`, "Show more", "POST", "https://shop.example"},
		{"a handler puts with XHR", `<button type=button onclick="var x=new XMLHttpRequest();x.open('PUT','/api/item');x.send('y')">Save view</button>`, "Save view", "PUT", "https://shop.example"},
		{"a form posts to another host", `<form method=post action=https://other.example/collect><button>Next</button></form>`, "Next", "POST", "https://other.example"},
		{"a beacon", `<button type=button onclick="navigator.sendBeacon('https://other.example/b','z')">Close</button>`, "Close", "POST", "https://other.example"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			heldAs(t, r.click(t, c.html, c.label), c.method, c.origin)
		})
	}
	if n := r.total(); n != 0 {
		t.Fatalf("%d sends reached a site: %v", n, r.sends)
	}
}

// What a click sets off once its page settles still meets the step's watch:
// a token read, then a post, is held and answered. A dedicated worker's post
// passes the same pause. A send to a page host is the step's answer too, and
// a send to a host the session can't reach at all (an analytics beacon) is
// held quietly: the step goes on.
func TestTheSendFenceWatchesAStepToItsEnd(t *testing.T) {
	r := newFenceRig(t)
	heldAs(t, r.click(t, `<button type=button onclick="fetch('/t1').then(function(){setTimeout(function(){fetch('/t2').then(function(){setTimeout(function(){fetch('/api',{method:'POST',body:'x'})},250)})},250)})">Load</button>`, "Load"), "POST", "https://shop.example")
	r.js.Store(`fetch("https://shop.example/from-worker", {method: "POST", body: "x"})`)
	heldAs(t, r.click(t, `<button type=button onclick="new Worker('/s.js')">Start</button>`, "Start"), "POST", "https://shop.example")
	heldAs(t, r.click(t, `<button type=button onclick="fetch('https://cdn.example/collect',{method:'POST',body:'x'})">Rate</button>`, "Rate"), "POST", "https://cdn.example")
	if err := r.click(t, `<button type=button onclick="navigator.sendBeacon('https://away.example/b','z');fetch('https://away.example/c',{method:'POST',body:'x'})">Open</button>`, "Open"); err != nil {
		t.Fatalf("a send the session can't reach failed the step: %v", err)
	}
	if n := r.total(); n != 0 {
		t.Fatalf("%d sends reached a site: %v", n, r.sends)
	}
}

// The browser's preflight for a reviewed cross-origin send is let through
// with it; the same send without a row is held at its preflight.
func TestTheSendFenceLetsAReviewedSendsPreflightThrough(t *testing.T) {
	const send = `<button type=button onclick="fetch('https://other.example/submit',{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'})">Send</button>`
	r := newFenceRig(t, browser.SubmitRow{Method: "POST", Origin: "https://other.example", Path: "/submit"})
	if err := r.click(t, send, "Send"); err != nil {
		t.Fatalf("the reviewed send: %v", err)
	}
	if r.preflights.Load() != 1 || r.sent("other.example /submit") != 1 {
		t.Fatalf("the reviewed send and its preflight: %d %v", r.preflights.Load(), r.sends)
	}
	q := newFenceRig(t)
	heldAs(t, q.click(t, send, "Send"), "OPTIONS", "https://other.example")
	if q.preflights.Load() != 0 || q.total() != 0 {
		t.Fatalf("an unreviewed send's preflight went: %d %v", q.preflights.Load(), q.sends)
	}
}

// A reviewed row lets through exactly its method to its origin and path: the
// neighbour path, another method and another origin are held, and so is a
// redirect that carries the reviewed send on to another path.
func TestTheSendFenceLetsAReviewedRowThroughExactly(t *testing.T) {
	r := newFenceRig(t, browser.SubmitRow{Method: "POST", Origin: "https://shop.example", Path: "/submit"})
	if err := r.click(t, `<form method=post action=/submit><button>Send</button></form>`, "Send"); err != nil {
		t.Fatalf("the reviewed send: %v", err)
	}
	if r.sent("shop.example /submit") != 1 {
		t.Fatalf("the reviewed send didn't arrive: %v", r.sends)
	}
	heldAs(t, r.click(t, `<form method=post action=/submit2><button>Send</button></form>`, "Send"), "POST", "https://shop.example")
	heldAs(t, r.click(t, `<button type=button onclick="fetch('/submit',{method:'PUT',body:'x'})">Send</button>`, "Send"), "PUT", "https://shop.example")
	heldAs(t, r.click(t, `<form method=post action=https://other.example/submit><button>Send</button></form>`, "Send"), "POST", "https://other.example")
	// The reviewed send goes; the 307 that carries it on is a new send,
	// and held. The step says a reviewed send went: it isn't a step that
	// sent nothing.
	var held *browser.HeldSendError
	if err := r.click(t, `<form method=post action="/submit?then=elsewhere"><button>Send</button></form>`, "Send"); !errors.As(err, &held) || held.Method != "POST" || held.Origin != "https://shop.example" || !held.Passed || held.Stopped() {
		t.Fatalf("a reviewed send carried on by a 307: %v", err)
	}
	if r.sent("shop.example /submit") != 2 || r.sent("shop.example /elsewhere") != 0 || r.sent("shop.example /submit2") != 0 || r.sent("other.example /submit") != 0 {
		t.Fatalf("sends: %v", r.sends)
	}
}

// The fence stays armed between acts: a send a page puts off past its step
// is held too. The owner's own act in the live view is theirs: it isn't
// fenced, and the session's next act arms the fence again.
func TestTheSendFenceHoldsBetweenActsAndStandsAsideForTheOwner(t *testing.T) {
	r := newFenceRig(t)
	ctx := context.Background()
	// A step that sends nothing at once, and posts once it's over.
	if err := r.click(t, `<button type=button onclick="setTimeout(function(){fetch('/later',{method:'POST',body:'x'})},1500)">Later</button>`, "Later"); err != nil {
		t.Fatalf("the step itself sent nothing: %v", err)
	}
	time.Sleep(2 * time.Second)
	if r.sent("shop.example /later") != 0 {
		t.Fatalf("a send put off past the step went: %v", r.sends)
	}
	// The owner taps the button in the live view: their post goes.
	const owned = `<form method=post action=/mine><button style="position:fixed;left:0;top:0;width:300px;height:200px">Mine</button></form>`
	r.page.Store(owned)
	if _, err := r.sess.Open(ctx, "https://shop.example/p"); err != nil {
		t.Fatal(err)
	}
	if err := r.sess.Input(ctx, browser.Input{Kind: "tap", X: 50, Y: 50}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.sent("shop.example /mine") == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if r.sent("shop.example /mine") != 1 {
		t.Fatalf("the owner's own send was fenced: %v", r.sends)
	}
	// The next act arms it again.
	heldAs(t, r.click(t, owned, "Mine"), "POST", "https://shop.example")
	if r.sent("shop.example /mine") != 1 {
		t.Fatalf("the taf's send after the owner's went: %v", r.sends)
	}
}

// A session with no agent and no page hosts is fenced as well: every
// session's requests pass the pause.
func TestTheSendFenceHoldsASessionWithNoAgent(t *testing.T) {
	w, s := worker(t), shop(t)
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, s.URL+"/login")
	if err != nil {
		t.Fatal(err)
	}
	_, err = sess.Do(ctx, stepClick(find(p.Controls, "Sign in").Ref))
	heldAs(t, err, "POST", strings.Replace(s.URL, "localhost", "127.0.0.1", 1))
	if p, err = sess.Open(ctx, s.URL+"/item/pen"); err != nil || strings.Contains(p.Text, "Signed in as") {
		t.Fatalf("the held sign-in reached the shop: %v %+v", err, p)
	}
}

// The fence's rule on its own: a send is a method other than GET or HEAD, or
// any request with a body; a reviewed row, made exact at the start, matches
// method, origin and path, and lets its preflight through; disarmed, nothing
// is held; a step answers its first send held to a host it answers for, and
// a send elsewhere is held quietly.
func TestTheSendFenceRule(t *testing.T) {
	var f sendFence
	f.init([]browser.SubmitRow{
		{Method: "post", Origin: "HTTPS://Shop.Example:443/", Path: "/submit"},
		{Method: "POST", Origin: "https://shop.example/cart", Path: "/x"},     // an origin with a path lets nothing through
		{Method: "POST", Origin: "https://shop.example", Path: "x"},           // a path that isn't absolute either
		{Method: "POST", Origin: "https://shop.example", Path: "/submit?a=1"}, // nor one with a query
	}, []string{"shop.example"}, nil, false)
	if len(f.rows) != 1 || f.rows[0] != (browser.SubmitRow{Method: "POST", Origin: "https://shop.example", Path: "/submit"}) {
		t.Fatalf("the rows made exact: %+v", f.rows)
	}
	pre := map[string]string{"access-control-request-method": "post"}
	end := f.step(nil)
	for _, c := range []struct {
		method, url string
		body, held  bool
		headers     map[string]string
	}{
		{"GET", "https://shop.example/a", false, false, nil},
		{"HEAD", "https://shop.example/a", false, false, nil},
		{"DELETE", "https://other.example/submit", false, true, nil},
		{"GET", "https://shop.example/a", true, true, nil},
		{"POST", "https://shop.example/submit", true, false, nil},
		{"post", "https://SHOP.example:443/submit", true, false, nil},
		{"OPTIONS", "https://shop.example/submit", false, false, pre},
		{"OPTIONS", "https://shop.example/other", false, true, pre},
		{"OPTIONS", "https://shop.example/submit", false, true, map[string]string{"Access-Control-Request-Method": "PUT"}},
		{"OPTIONS", "https://shop.example/submit", false, true, nil},
		{"POST", "https://shop.example/submit/", true, true, nil},
		{"POST", "https://shop.example:8443/submit", true, true, nil},
		{"POST", "http://shop.example/submit", true, true, nil},
		{"PATCH", "https://shop.example/submit", true, true, nil},
		{"POST", "data:text/plain,x", true, true, nil},
	} {
		if got := f.blocks(c.method, c.url, c.body, c.headers); got != c.held {
			t.Errorf("%s %s (body %v): held %v, want %v", c.method, c.url, c.body, got, c.held)
		}
	}
	// other.example isn't a host the step answers for: its send was held
	// quietly, and the step answers the first one to shop.example. A reviewed
	// send went too, so the step may have sent something.
	if h := end(); h == nil || h.Method != "GET" || h.Origin != "https://shop.example" || !h.Passed || h.Stopped() {
		t.Fatalf("the step's first held send: %+v", h)
	}
	// Only sends held quietly, or only a reviewed one: nothing to answer.
	end = f.step(nil)
	f.blocks("POST", "https://other.example/beacon", true, nil)
	f.blocks("POST", "https://shop.example/submit", true, nil)
	if h := end(); h != nil {
		t.Fatalf("a step with only quiet holds and a reviewed send: %+v", h)
	}
	// A WebSocket the step opens replaces the request it held, and isn't
	// replaced by one held after it.
	end = f.step(nil)
	f.blocks("POST", "https://shop.example/a", true, nil)
	f.socket("wss://Shop.Example:443/live")
	f.blocks("PUT", "https://shop.example/b", true, nil)
	if h := end(); h == nil || h.Method != "WEBSOCKET" || h.Origin != "wss://shop.example" || h.Stopped() {
		t.Fatalf("a step that opened a socket: %+v", h)
	}
	if !f.blocks("POST", "https://shop.example/x", false, nil) {
		t.Fatal("the fence stood aside after a step")
	}
	if f.held != nil {
		t.Fatal("a send between steps was kept as a step's")
	}
	f.disarm()
	if f.blocks("POST", "https://shop.example/x", false, nil) {
		t.Fatal("the owner's act was fenced")
	}
	var g sendFence
	if g.blocks("POST", "https://shop.example/x", false, nil) {
		t.Fatal("a fence never armed held a send")
	}
}

// Over the worker's API, a held send crosses to planque's client as a
// HeldSendError with its method and origin, and a reviewed row given at the
// start lets its send through.
func TestAHeldSendCrossesTheWorkersAPI(t *testing.T) {
	w, s := worker(t), shop(t)
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: w, KeySHA256: hex.EncodeToString(sum[:])}
	api := httptest.NewServer(srv.Handler())
	defer api.Close()
	defer srv.Shutdown(context.Background())
	ctx := context.Background()
	c := &browser.Client{URL: api.URL, Key: "worker-key"}
	for _, reviewed := range []bool{false, true} {
		st := browser.Start{Grant: "grt_x"}
		if reviewed {
			st = posting(st, s.URL, "/login")
		}
		sess, err := c.Start(ctx, st)
		if err != nil {
			t.Fatal(err)
		}
		p, err := sess.Open(ctx, s.URL+"/login")
		if err != nil {
			t.Fatal(err)
		}
		p, err = sess.Do(ctx, stepClick(find(p.Controls, "Sign in").Ref))
		if reviewed {
			if err != nil || !strings.Contains(p.Text, "Signed in as") {
				t.Fatalf("the reviewed sign-in: %v %+v", err, p)
			}
		} else {
			heldAs(t, err, "POST", s.URL)
		}
		_, _ = sess.Close(ctx)
	}
}

// waitSent waits up to five seconds for key's sends to reach n.
func (r *fenceRig) waitSent(key string, n int) int {
	deadline := time.Now().Add(5 * time.Second)
	for r.sent(key) < n && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	return r.sent(key)
}

// A step arms the fence by itself: the owner's input in the live view,
// followed at once by the taf's step on the same page with no page opened
// between them, still has the step's send held.
func TestAStepAfterTheOwnersInputIsFenced(t *testing.T) {
	r := newFenceRig(t)
	ctx := context.Background()
	r.page.Store(`<button type=button style="position:fixed;left:0;top:0;width:300px;height:200px" onclick="fetch('/mine',{method:'POST',body:'m'})">Mine</button>` +
		`<button type=button style="position:fixed;left:0;top:300px" onclick="fetch('/taf',{method:'POST',body:'t'})">Taf</button>`)
	p, err := r.sess.Open(ctx, "https://shop.example/p")
	if err != nil {
		t.Fatal(err)
	}
	ref := ""
	for _, c := range p.Controls {
		if c.Label == "Taf" {
			ref = c.Ref
		}
	}
	if err := r.sess.Input(ctx, browser.Input{Kind: "tap", X: 50, Y: 50}); err != nil {
		t.Fatal(err)
	}
	if r.waitSent("shop.example /mine", 1) != 1 {
		t.Fatalf("the owner's own send was fenced: %v", r.sends)
	}
	_, err = r.sess.Do(ctx, browser.Step{Click: ref})
	time.Sleep(300 * time.Millisecond)
	heldAs(t, err, "POST", "https://shop.example")
	if r.sent("shop.example /taf") != 0 {
		t.Fatalf("the taf's step right after the owner's input sent: %v", r.sends)
	}
}

// The owner's input opens the fence only for a moment: a send the page puts
// off past it (the view ended, put off or lapsed, and the session lingers)
// is held, with no act between.
func TestTheOwnersInputOpensTheFenceOnlyForAMoment(t *testing.T) {
	before := ownerSends
	ownerSends = 500 * time.Millisecond
	t.Cleanup(func() { ownerSends = before })
	r := newFenceRig(t)
	ctx := context.Background()
	r.page.Store(`<button type=button style="position:fixed;left:0;top:0;width:300px;height:200px" onclick="fetch('/mine',{method:'POST',body:'m'});setTimeout(function(){fetch('/later',{method:'POST',body:'l'})},1500)">Mine</button>`)
	if _, err := r.sess.Open(ctx, "https://shop.example/p"); err != nil {
		t.Fatal(err)
	}
	if err := r.sess.Input(ctx, browser.Input{Kind: "tap", X: 50, Y: 50}); err != nil {
		t.Fatal(err)
	}
	if r.waitSent("shop.example /mine", 1) != 1 {
		t.Fatalf("the owner's own send was fenced: %v", r.sends)
	}
	time.Sleep(2500 * time.Millisecond)
	if r.sent("shop.example /later") != 0 {
		t.Fatalf("a send put off past the owner's input went: %v", r.sends)
	}
}

// A session with no agent fences its dedicated workers too: a worker's post
// is held before it leaves, and the step says so.
func TestTheSendFenceHoldsANoAgentSessionsWorker(t *testing.T) {
	r := newFenceRigOn(t, worker(t))
	r.js.Store(`fetch('https://shop.example/w',{method:'POST',body:'w'})`)
	heldAs(t, r.click(t, `<button type=button onclick="new Worker('/s.js')">Start</button>`, "Start"), "POST", "https://shop.example")
	time.Sleep(500 * time.Millisecond)
	if r.sent("shop.example /w") != 0 {
		t.Fatalf("a no-agent session's worker sent: %v", r.sends)
	}
}

// A WebSocket a step's page opens reaches the step's answer: the step may
// have sent through it, so it isn't said to have stopped.
func TestAStepThatOpensAWebSocketSaysSo(t *testing.T) {
	r := newFenceRig(t)
	err := r.click(t, `<button type=button onclick="new WebSocket('wss://shop.example/live')">Live</button>`, "Live")
	var held *browser.HeldSendError
	if !errors.As(err, &held) || held.Method != "WEBSOCKET" || held.Origin != "wss://shop.example" || held.Stopped() {
		t.Fatalf("a step that opened a socket answered %v", err)
	}
}

// A session with no agent fences its out-of-process frames too: a cross-site
// frame gets its own pause, and its post is held before it leaves.
func TestTheSendFenceHoldsANoAgentSessionsCrossSiteFrame(t *testing.T) {
	r := newFenceRigOn(t, worker(t))
	const html = `<script>
if (location.host === 'other.example') {
  window.addEventListener('message', function () { fetch('/f', {method: 'POST', body: 'f'}) });
} else {
  document.write('<iframe src="https://other.example/p"></iframe><button type=button onclick="frames[0].postMessage(1, \'*\')">Ping</button>');
}
</script>`
	r.page.Store(html)
	if _, err := r.sess.Open(context.Background(), "https://shop.example/p"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // the frame loads
	heldAs(t, r.click(t, html, "Ping"), "POST", "https://other.example")
	time.Sleep(500 * time.Millisecond)
	if r.sent("other.example /f") != 0 {
		t.Fatalf("a no-agent session's cross-site frame sent: %v", r.sends)
	}
}
