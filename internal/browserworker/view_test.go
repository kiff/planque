package browserworker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"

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
	w.Map = map[string]string{"shop.example:443": shop.Listener.Addr().String(), "other.example:443": other.Listener.Addr().String()}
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
	sel, _ := json.Marshal(target)
	refRaw, err := r.sess.treeEval(ctx, id, `globalThis.__planqueTree.refOf(document.querySelector(`+string(sel)+`))`)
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

// A page whose handler opens a WebSocket during a view act fails the act
// as a send (sent_data): a WebSocket isn't a request the session's pause
// sees, and Chrome's blocked URLs don't stop its handshake, so the worker
// watches for one. A socket opened outside an act is no view act's.
func TestAViewActThatOpensAWebSocketIsASend(t *testing.T) {
	r := newViewRig(t)
	html := `<ul><li><span>Pens</span></li></ul>` +
		`<button id="t" type="button" onclick="window.__ws = new WebSocket('wss://shop.example/ws'); document.body.dataset.ws = 'opened'">Show more</button>`
	out := r.act(t, html, "#t", "")
	if out["error"] != browser.CodeSentData {
		t.Fatalf("a view act that opened a WebSocket answered %v, want %s", out, browser.CodeSentData)
	}
	ctx := context.Background()
	id, _ := r.sess.treeContext(ctx)
	opened, _ := r.sess.treeEval(ctx, id, `document.body.dataset.ws || ""`)
	if string(opened) != `"opened"` {
		t.Fatalf("the handler didn't run: %s", opened)
	}
	// The same button, with a handler that opens nothing, runs.
	out = r.act(t, `<ul><li><span>Pens</span></li></ul><button id="t" type="button" onclick="document.body.dataset.more = '1'">Show more</button>`, "#t", "")
	if out["error"] != nil {
		t.Fatalf("a view act with no socket: %v", out)
	}
}
