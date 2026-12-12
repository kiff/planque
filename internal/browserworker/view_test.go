package browserworker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// viewRig is a hosted session with an agent on shop.example (the vector's
// site), its pages served by a test server, and other.example off its
// sites; it counts the sends that reach either.
type viewRig struct {
	sess        *session
	page        atomic.Value // the case's HTML at /tv
	worker      atomic.Value // the case's service worker script, at /sw.js
	shopSends   atomic.Int32
	otherVisits atomic.Int32
	wsTries     atomic.Int32 // WebSocket handshakes that reached the shop
}

func newViewRig(t *testing.T) *viewRig {
	t.Helper()
	w, _ := agentWorker(t)
	r := &viewRig{}
	r.page.Store("")
	r.worker.Store("")
	shop := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, q *http.Request) {
		if q.Method != http.MethodGet && q.Method != http.MethodHead {
			r.shopSends.Add(1)
		}
		if strings.EqualFold(q.Header.Get("Upgrade"), "websocket") {
			r.wsTries.Add(1)
			http.Error(rw, "no", http.StatusForbidden)
			return
		}
		switch q.URL.Path {
		case "/tv":
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = rw.Write([]byte("<!doctype html><html lang=en><head><title>TVs</title></head><body>" + r.page.Load().(string) + "</body></html>"))
		case "/out":
			http.Redirect(rw, q, "https://other.example/deals", http.StatusFound)
		case "/sw.js":
			rw.Header().Set("Content-Type", "text/javascript")
			_, _ = rw.Write([]byte(r.worker.Load().(string)))
		case "/robots.txt":
			http.NotFound(rw, q)
		default:
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = rw.Write([]byte("<!doctype html><title>Page</title><p>A page</p>"))
		}
	}))
	t.Cleanup(shop.Close)
	other := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, q *http.Request) { r.otherVisits.Add(1) }))
	t.Cleanup(other.Close)
	w.Map = map[string]string{"shop.example:443": shop.Listener.Addr().String(), "www.shop.example:443": shop.Listener.Addr().String(), "other.example:443": other.Listener.Addr().String()}
	w.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("169.254.170.2")}, nil
	}
	ctx := context.Background()
	s, err := w.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.Close(ctx) })
	r.sess = s.(*session)
	return r
}

// act loads html at https://shop.example/tv, reads it, and runs a view act
// on the element at target (its kind from the read), answering the view's
// answer.
func (r *viewRig) act(t *testing.T, html, target, choose string) map[string]any {
	t.Helper()
	sel, _ := json.Marshal(target)
	return r.actAt(t, html, `document.querySelector(`+string(sel)+`)`, choose)
}

// actAt is act on the element a page expression finds (one in a shadow root).
func (r *viewRig) actAt(t *testing.T, html, target, choose string) map[string]any {
	t.Helper()
	ctx := context.Background()
	r.page.Store(html)
	if _, err := r.sess.Open(ctx, "https://shop.example/tv"); err != nil {
		t.Fatal(err)
	}
	raw, err := r.sess.ReadPage(ctx, browser.TreeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var read struct {
		ReadID string     `json:"read_id"`
		Tree   []treeNode `json:"tree"`
	}
	if err := json.Unmarshal(raw, &read); err != nil || read.ReadID == "" {
		t.Fatalf("the read: %v %s", err, raw)
	}
	id, _ := r.sess.treeContext(ctx)
	refRaw, err := r.sess.treeEval(ctx, id, `globalThis.__planqueTree.refOf(`+target+`)`)
	if err != nil {
		t.Fatal(err)
	}
	var ref string
	_ = json.Unmarshal(refRaw, &ref)
	var node treeNode
	for _, n := range flat(read.Tree, nil) {
		if n.Ref == ref {
			node = n
		}
	}
	if node.Act == "" {
		t.Fatalf("the target %s (%s) carries no act in the read: %s", target, ref, raw)
	}
	out, err := r.sess.View(ctx, browser.ViewRequest{ReadID: read.ReadID, Ref: ref, Kind: node.Act, Choose: choose})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	return m
}

// The hosted browser's view acts hold the shared vector's fence cases: a
// send while the act runs is blocked and fails it (sent_data), to the shop
// or a payment host, through the page or a service worker; a move off the
// sites is off_site, a redirect included; a select or page act that lands
// in the cart is refused_word. An on-site link runs, and answers the read
// after it with in_address.
func TestTheHostedViewFenceHoldsTheSharedVector(t *testing.T) {
	raw, err := os.ReadFile("../browser/testdata/browser-read.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		ViewActs []viewCase `json:"view_acts"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	r := newViewRig(t)
	for _, c := range v.ViewActs {
		if !c.Fence {
			continue
		}
		t.Run(c.About, func(t *testing.T) {
			r.worker.Store(c.Worker)
			html := c.HTML
			if c.Worker != "" {
				// The page tries to register its worker: the session never lets it.
				html += `<script>navigator.serviceWorker && navigator.serviceWorker.register("/sw.js").catch(() => {});</script>`
			}
			sends := r.shopSends.Load()
			out := r.act(t, html, c.Target, c.Choose)
			if c.Worker != "" {
				// The hosted browser registers no service worker (a worker's
				// requests can't be paused), so the page's handler has none
				// to hand its send to: the act runs, and nothing is sent.
				id, _ := r.sess.treeContext(context.Background())
				ctl, _ := r.sess.treeEval(context.Background(), id, `!!(navigator.serviceWorker && navigator.serviceWorker.controller)`)
				if string(ctl) != "false" || (out["error"] != nil && out["error"] != c.Reason) {
					t.Fatalf("a service worker: controller %s, answer %v", ctl, out)
				}
			} else if c.Runs {
				// A case that runs under the fence (a menu item that changes only the query or the fragment): no error,
				// and the read after it.
				if out["error"] != nil || out["read_id"] == nil {
					t.Fatalf("answered %v, want the read after it", out)
				}
			} else if out["error"] != c.Reason {
				t.Fatalf("answered %v, want %s", out, c.Reason)
			}
			if got := r.shopSends.Load() - sends; got != 0 {
				t.Fatalf("%d sends reached the shop", got)
			}
		})
	}
	if n := r.otherVisits.Load(); n != 0 {
		t.Errorf("other.example got %d requests", n)
	}
	// An on-site link runs: the read after it, its address changed.
	out := r.act(t, `<a id="t" href="https://shop.example/tv2?sort=price_asc">Price: low to high</a>`, "#t", "")
	if out["error"] != nil || out["in_address"] != true || out["read_id"] == nil || !strings.Contains(out["url"].(string), "/tv2") {
		t.Fatalf("an on-site link: %v", out)
	}
}

// A hosted session with an agent registers no service worker, whose
// requests no pause sees: not through navigator.serviceWorker, nor through
// ServiceWorkerContainer.prototype, from the page's own script.
func TestAHostedPageRegistersNoServiceWorker(t *testing.T) {
	r := newViewRig(t)
	r.worker.Store("self.onfetch = () => {};")
	r.page.Store("<p>A page</p>")
	ctx := context.Background()
	if _, err := r.sess.Open(ctx, "https://shop.example/tv"); err != nil {
		t.Fatal(err)
	}
	for _, expr := range []string{
		`navigator.serviceWorker.register("/sw.js")`,
		`ServiceWorkerContainer.prototype.register.call(navigator.serviceWorker, "/sw.js")`,
		`(() => { try { delete ServiceWorkerContainer.prototype.register; } catch (e) {} return ServiceWorkerContainer.prototype.register.call(navigator.serviceWorker, "/sw.js"); })()`,
	} {
		var ev struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		// In the page's own world, as its script would.
		if err := r.sess.c.call(ctx, r.sess.sid, "Runtime.evaluate", map[string]any{"expression": expr + `.then(() => "registered", (e) => "refused: " + e.message)`, "awaitPromise": true, "returnByValue": true}, &ev); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(ev.Result.Value, "refused") {
			t.Errorf("%s: %q", expr, ev.Result.Value)
		}
	}
}

// No WebSocket opened during a view act reaches the shop, from the page, a
// dedicated worker or a frame: the session's proxy opens no new connection
// while the act runs, and a WebSocket's handshake always takes one. The act
// answers sent_data for a socket it saw. A socket opened outside an act
// does reach the shop, so the test sees the hold, not a page that can't
// connect.
func TestNoWebSocketOpenedDuringAViewActReachesTheShop(t *testing.T) {
	r := newViewRig(t)
	ctx := context.Background()
	for _, c := range []struct{ about, handler string }{
		{"the page", `window.__ws = new WebSocket('wss://shop.example/ws')`},
		{"a dedicated worker", `startWorker()`},
		{"a socket a little after the click", `setTimeout(() => { window.__ws = new WebSocket('wss://shop.example/ws') }, 150)`},
	} {
		t.Run(c.about, func(t *testing.T) {
			before := r.wsTries.Load()
			html := `<script>function startWorker() { const src = "new WebSocket('wss://shop.example/ws'); setTimeout(() => new WebSocket('wss://shop.example/ws2'), 100);"; window.__w = new Worker(URL.createObjectURL(new Blob([src], {type: "text/javascript"}))); }</script>` +
				`<ul><li><span>Pens</span></li></ul><button id="t" type="button" aria-expanded="false" aria-controls="more" onclick="` + c.handler + `; document.body.dataset.ran = '1'">Show more</button><ul id="more" hidden><li>More</li></ul>`
			out := r.act(t, html, "#t", "")
			if n := r.wsTries.Load() - before; n != 0 {
				t.Fatalf("%d WebSocket handshakes reached the shop during the act (answer %v)", n, out)
			}
			id, _ := r.sess.treeContext(ctx)
			ran, _ := r.sess.treeEval(ctx, id, `document.body.dataset.ran || ""`)
			if string(ran) != `"1"` {
				t.Fatalf("the handler didn't run: %s", ran)
			}
			if c.about == "the page" && out["error"] != browser.CodeSentData {
				t.Fatalf("a page's socket answered %v, want %s", out, browser.CodeSentData)
			}
		})
	}
	// The same button, opening nothing, runs.
	if out := r.act(t, `<ul><li><span>Pens</span></li></ul><button id="t" type="button" aria-expanded="false" aria-controls="more" onclick="document.body.dataset.more = '1'">Show more</button><ul id="more" hidden><li>More</li></ul>`, "#t", ""); out["error"] != nil {
		t.Fatalf("a view act with no socket: %v", out)
	}
	// Outside an act, the page's socket does try the shop.
	before := r.wsTries.Load()
	var ev struct{}
	if err := r.sess.c.call(ctx, r.sess.sid, "Runtime.evaluate", map[string]any{"expression": `new Promise((ok) => { const w = new WebSocket('wss://shop.example/ws'); w.onerror = w.onclose = () => ok(1); setTimeout(() => ok(0), 3000); })`, "awaitPromise": true, "returnByValue": true}, &ev); err != nil {
		t.Fatal(err)
	}
	if r.wsTries.Load() == before {
		t.Fatal("a socket outside an act never reached the shop, so the test can't tell the hold from a page that can't connect")
	}
}

// A hosted page has no SharedWorker: a shared worker isn't attached to its
// page, so its requests (a POST, a socket) would go around the session's
// pause and a view act's fence. The page's own world and a frame's alike.
func TestAHostedPageHasNoSharedWorker(t *testing.T) {
	r := newViewRig(t)
	r.page.Store(`<iframe id="f" src="https://shop.example/frame"></iframe>`)
	ctx := context.Background()
	if _, err := r.sess.Open(ctx, "https://shop.example/tv"); err != nil {
		t.Fatal(err)
	}
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	expr := `typeof SharedWorker + "/" + (document.getElementById("f").contentWindow ? typeof document.getElementById("f").contentWindow.SharedWorker : "none")`
	if err := r.sess.c.call(ctx, r.sess.sid, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Result.Value != "undefined/undefined" {
		t.Fatalf("SharedWorker in the page / its frame: %s", ev.Result.Value)
	}
}

// A dedicated worker the act's handler starts, POSTing to the shop on the
// page's open connection (no new one, so the proxy's hold doesn't apply),
// is still stopped: the session's pause sees a dedicated worker's requests,
// and the act answers sent_data with nothing at the shop.
func TestADedicatedWorkersPostDuringAViewActIsASend(t *testing.T) {
	r := newViewRig(t)
	html := `<script>function startWorker() { const src = "fetch('https://shop.example/cart/add', {method: 'POST', body: 'item=1'}).catch(() => {});"; window.__w = new Worker(URL.createObjectURL(new Blob([src], {type: "text/javascript"}))); }</script>` +
		`<ul><li><span>Pens</span></li></ul><button id="t" type="button" aria-expanded="false" aria-controls="more" onclick="startWorker()">Show more</button><ul id="more" hidden><li>More</li></ul>`
	sends := r.shopSends.Load()
	out := r.act(t, html, "#t", "")
	if out["error"] != browser.CodeSentData {
		t.Fatalf("a dedicated worker's POST answered %v, want %s", out, browser.CodeSentData)
	}
	if got := r.shopSends.Load() - sends; got != 0 {
		t.Fatalf("%d sends reached the shop", got)
	}
}

// A link view act to a listed host the page has no connection to yet needs
// a new connection, which the act's fence holds: it answers
// connection_held (open the address instead), not off_site. Opened
// outside an act, the same address loads.
func TestALinkActThatNeedsANewConnectionSaysSo(t *testing.T) {
	r := newViewRig(t)
	out := r.act(t, `<a id="t" href="https://www.shop.example/tv2?sort=price_asc">Price: low to high</a>`, "#t", "")
	if out["error"] != browser.CodeConnectionHeld {
		t.Fatalf("a link to a host with no connection answered %v, want %s", out, browser.CodeConnectionHeld)
	}
	if r.sess.proxy.Held() == 0 {
		t.Fatal("the proxy held nothing")
	}
	page, err := r.sess.Open(context.Background(), "https://www.shop.example/tv2?sort=price_asc")
	if err != nil || !strings.Contains(page.URL, "www.shop.example") {
		t.Fatalf("the address opened outside an act: %v %v", page.URL, err)
	}
}

// A view act other than a link runs only on an https page with a host: the
// address its page is held to. On the browser's own error page (a host, but
// not https) it answers not_a_view, and runs nothing.
func TestAViewActOffAnHTTPSPageRunsNothing(t *testing.T) {
	r := newViewRig(t)
	ctx := context.Background()
	r.page.Store(`<div role="menubar"><div role="menuitem" id="t" onclick="document.title='ran'">Newest</div></div>`)
	if _, err := r.sess.Open(ctx, "https://shop.example/tv"); err != nil {
		t.Fatal(err)
	}
	raw, err := r.sess.ReadPage(ctx, browser.TreeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var read struct {
		ReadID string     `json:"read_id"`
		Tree   []treeNode `json:"tree"`
	}
	if err := json.Unmarshal(raw, &read); err != nil || read.ReadID == "" {
		t.Fatalf("the read: %v %s", err, raw)
	}
	var ref string
	for _, n := range flat(read.Tree, nil) {
		if n.Act == "select" {
			ref = n.Ref
		}
	}
	if ref == "" {
		t.Fatalf("no select act in the read: %s", raw)
	}
	// The tab is sent to a plain http address: it ends on the browser's
	// error page, which has a host but isn't https.
	_ = r.sess.c.call(ctx, r.sess.sid, "Page.navigate", map[string]any{"url": "http://shop.example/tv"}, nil)
	var at string
	for i := 0; i < 50; i++ {
		at, _ = r.sess.address(ctx)
		if u, err := url.Parse(at); err == nil && u.Scheme != "https" && u.Hostname() != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if u, err := url.Parse(at); err != nil || u.Scheme == "https" || u.Hostname() == "" {
		t.Fatalf("the tab isn't on a page with a host that isn't https: %q", at)
	}
	out, err := r.sess.View(ctx, browser.ViewRequest{ReadID: read.ReadID, Ref: ref, Kind: "select"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	if m["error"] != browser.CodeNotAView {
		t.Fatalf("a view act on %q answered %v, want %s", at, m, browser.CodeNotAView)
	}
}

// A disclosure inside an open shadow root (a help page's question built as a
// web component) names what it opens by an id in its own root, which the
// document can't see. Looked up in the element's own root, it opens in place.
func TestADisclosureInsideAShadowRootOpensInPlace(t *testing.T) {
	r := newViewRig(t)
	html := `<help-faq></help-faq><script>
const host = document.querySelector("help-faq");
const root = host.attachShadow({mode: "open"});
root.innerHTML = '<button id="q" type="button" aria-expanded="false" aria-controls="a">When does it ship?</button><div id="a" hidden>Two working days.</div>';
root.querySelector("#q").addEventListener("click", (e) => { e.target.setAttribute("aria-expanded", "true"); root.querySelector("#a").hidden = false; });
</script>`
	if out := r.actAt(t, html, `document.querySelector("help-faq").shadowRoot.querySelector("#q")`, ""); out["error"] != nil {
		t.Fatalf("the shadow disclosure: %v", out)
	}
	id, _ := r.sess.treeContext(context.Background())
	open, _ := r.sess.treeEval(context.Background(), id, `document.querySelector("help-faq").shadowRoot.querySelector("#a").hidden`)
	if string(open) != "false" {
		t.Fatalf("the answer is still hidden: %s", open)
	}
}
