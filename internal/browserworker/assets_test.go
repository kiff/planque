package browserworker

import (
	"context"
	"errors"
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

// A shop whose products come from its asset host: with the host among the
// session's page hosts, the page's script, its style and its read load and
// the products show; without it, the page is empty, as Otto's was on 29 Nov.
// Either way the asset host never gets a page, a frame, a form post, a
// beacon or a POST: real Chromium, the worker's own proxy and interception.
func TestPageHostsServeAPagesAssetsOnly(t *testing.T) {
	if _, err := chromePath(""); err != nil {
		t.Skip(err)
	}
	var sent, pages, sockets atomic.Int32
	cdn := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			sent.Add(1)
		}
		// A WebSocket's handshake or an event stream: what must never reach it.
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || r.URL.Path == "/events" {
			sockets.Add(1)
			http.Error(w, "no", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/app.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Header().Set("Access-Control-Allow-Origin", "*")
			_, _ = w.Write([]byte(`
fetch("https://cdn.example/products.json").then(r => r.json()).then(list => {
  for (const p of list) { const li = document.createElement("li"); li.textContent = p; document.getElementById("list").appendChild(li); }
  document.title = "Loaded";
});
fetch("https://cdn.example/collect", {method: "POST", body: "who=owner"}).catch(() => {});
const img = new Image(); img.src = "https://cdn.example/away.png";
try { navigator.sendBeacon("https://cdn.example/beacon", "who=owner"); } catch (e) {}
try { const ws = new WebSocket("wss://cdn.example/socket"); ws.onopen = () => ws.send("who=owner"); } catch (e) {}
try { new EventSource("https://cdn.example/events"); } catch (e) {}
try { new Worker(URL.createObjectURL(new Blob(['try { new WebSocket("wss://cdn.example/socket-from-worker") } catch (e) {}'], {type: "text/javascript"}))); } catch (e) {}
const f = document.createElement("iframe"); f.src = "https://cdn.example/frame"; document.body.appendChild(f);
`))
		case "/products.json":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Access-Control-Allow-Origin", "*")
			_, _ = w.Write([]byte(`["TV 55 inch, 499 EUR", "TV 50 inch, 429 EUR"]`))
		case "/away.png":
			// A redirect off the page hosts: the worker's fetch never follows it.
			http.Redirect(w, r, "https://elsewhere.example/pixel.png", http.StatusFound)
		case "/site.css":
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte(`h1 { color: rgb(1, 2, 3); }`))
		default:
			// A page, a frame or anything else: what must never be reached.
			pages.Add(1)
			_, _ = w.Write([]byte(`<html><body>cdn page</body></html>`))
		}
	}))
	defer cdn.Close()
	var away atomic.Int32
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { away.Add(1) }))
	defer elsewhere.Close()
	shop := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<html><head><title>Shop</title><link rel="stylesheet" href="https://cdn.example/site.css"></head>
<body><h1>Search</h1><ul id="list"></ul><script src="https://cdn.example/app.js"></script></body></html>`))
		case "/form":
			_, _ = w.Write([]byte(`<html><body><form id="f" method="post" action="https://cdn.example/collect"><input name="who" value="owner"></form>
<script>document.getElementById("f").submit()</script></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer shop.Close()

	w := &Local{Options: Options{
		AllowLocal:   true,
		NavigateWait: 20 * time.Second,
		Map: map[string]string{
			"shop.example:443":      shop.Listener.Addr().String(),
			"cdn.example:443":       cdn.Listener.Addr().String(),
			"elsewhere.example:443": elsewhere.Listener.Addr().String(),
		},
		// Every name answers with a private address: only the tests' map
		// reaches anything, and only for a host the proxy allows.
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("169.254.170.2")}, nil
		},
	}}
	ctx := context.Background()

	// Without the page host, the page's products never come.
	plain, err := w.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := plain.Open(ctx, "https://shop.example/")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.Text, "499 EUR") {
		t.Fatalf("products without the page host: %q", p.Text)
	}
	plain.Close(ctx)

	sess, err := w.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example"}, PageHosts: []string{"cdn.example"}})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	if _, err := sess.Open(ctx, "https://shop.example/"); err != nil {
		t.Fatal(err)
	}
	// The script runs after load: wait for its read to land.
	deadline := time.Now().Add(10 * time.Second)
	for {
		p, err = sess.(browser.Looker).Look(ctx)
		if err == nil && strings.Contains(p.Text, "499 EUR") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the products never showed with the page host: %q %v", p.Text, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !strings.Contains(p.Text, "429 EUR") {
		t.Errorf("only part of the products: %q", p.Text)
	}

	// The asset host as a page: refused, never reached.
	if _, err := sess.Open(ctx, "https://cdn.example/"); err == nil {
		t.Error("the asset host opened as a page")
	}
	// A form posting to it: never sent.
	_, _ = sess.Open(ctx, "https://shop.example/form")
	time.Sleep(time.Second)

	if n := sent.Load(); n != 0 {
		t.Errorf("the asset host got %d requests that send (a POST, a beacon, a form)", n)
	}
	if n := pages.Load(); n != 0 {
		t.Errorf("the asset host served %d pages or frames", n)
	}
	if n := away.Load(); n != 0 {
		t.Errorf("a redirect off the page hosts was followed %d times", n)
	}
	if n := sockets.Load(); n != 0 {
		t.Errorf("the asset host got %d WebSocket handshakes or event streams", n)
	}
}

// Page hosts are host names, exact, and none of the session's own sites.
func TestPageHostsAreCheckedHostNames(t *testing.T) {
	got, err := pageHosts([]string{"CDN.example", "cdn.example", "www.shop.example", "consent.example"}, []string{"shop.example"})
	if err != nil || strings.Join(got, ",") != "cdn.example,consent.example" {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"https://cdn.example", "cdn.example/x", "169.254.170.2", "localhost", "co.uk"} {
		if _, err := pageHosts([]string{bad}, []string{"shop.example"}); err == nil {
			t.Errorf("%q taken as a page host", bad)
		}
	}
	if got, err := pageHosts(nil, nil); got != nil || err != nil {
		t.Errorf("none: %v %v", got, err)
	}
}

// Only a GET or HEAD of an asset goes to a page host.
func TestOnlyAnAssetGoesToAPageHost(t *testing.T) {
	for _, c := range []struct {
		method, kind string
		ok           bool
	}{
		{"GET", "Image", true}, {"GET", "Script", true}, {"GET", "Stylesheet", true}, {"GET", "Font", true}, {"GET", "Fetch", true}, {"HEAD", "XHR", true},
		{"GET", "Document", false}, {"POST", "Fetch", false}, {"POST", "Document", false}, {"POST", "Ping", false}, {"GET", "Ping", false},
		{"GET", "Other", false}, {"GET", "WebSocket", false}, {"GET", "Prefetch", false}, {"PUT", "XHR", false},
	} {
		if got := asAsset(c.method, c.kind); got != c.ok {
			t.Errorf("%s %s: %v, want %v", c.method, c.kind, got, c.ok)
		}
	}
}

// The worker's own fetch of a page's asset: rebuilt headers only (no cookie,
// authorization or referrer reaches the page host), no Set-Cookie handed to
// the browser, each asset and the session's bytes capped, and at most so
// many at once, with a bounded queue.
func TestAPageHostFetchCarriesNothingAndIsBounded(t *testing.T) {
	var mu sync.Mutex
	var seen []http.Header
	// /slow holds its request until release, and says on started when one
	// is in; release is closed once, at the latest when the test ends, so a
	// failure never leaves the server waiting.
	release, started := make(chan struct{}), make(chan struct{}, 2)
	var releaseOnce sync.Once
	letGo := func() { releaseOnce.Do(func() { close(release) }) }
	defer letGo()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		switch r.URL.Path {
		case "/big":
			_, _ = w.Write(make([]byte, 2048))
		case "/slow":
			started <- struct{}{}
			<-release
			_, _ = w.Write([]byte("ok"))
		default:
			w.Header().Set("Set-Cookie", "tracker=1; Path=/")
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("png"))
		}
	}))
	defer srv.Close()
	newFetch := func() *assetFetch { return &assetFetch{client: srv.Client(), slots: make(chan struct{}, assetSlots)} }
	ctx := context.Background()

	f := newFetch()
	code, headers, body, err := f.get(ctx, "GET", srv.URL+"/pic.png", map[string]string{
		"Cookie": "session=owner", "Authorization": "Bearer x", "Referer": "https://shop.example/search?q=tv",
		"Accept": "image/*", "Origin": "https://shop.example", "X-Other": "y"})
	if err != nil || code != 200 || string(body) != "png" {
		t.Fatalf("the fetch: %d %q %v", code, body, err)
	}
	h := seen[len(seen)-1]
	for _, k := range []string{"Cookie", "Authorization", "Referer", "X-Other"} {
		if h.Get(k) != "" {
			t.Errorf("%s reached the page host: %q", k, h.Get(k))
		}
	}
	if h.Get("Accept") != "image/*" || h.Get("Origin") != "https://shop.example" {
		t.Errorf("the headers a CDN needs didn't go: %v", h)
	}
	for _, kv := range headers {
		if strings.EqualFold(kv["name"], "Set-Cookie") {
			t.Errorf("Set-Cookie handed to the browser: %v", kv)
		}
	}

	// One asset past the cap is failed.
	was := maxAsset
	maxAsset = 1024
	if _, _, _, err := newFetch().get(ctx, "GET", srv.URL+"/big", nil); err == nil {
		t.Error("an asset past the cap was taken")
	}
	maxAsset = was

	// The session's bytes are capped: past the budget, nothing more is fetched.
	wasBudget := assetBudget
	assetBudget = 2048
	f = newFetch()
	_, _, _, _ = f.get(ctx, "GET", srv.URL+"/big", nil)
	n := len(seen)
	if _, _, _, err := f.get(ctx, "GET", srv.URL+"/pic.png", nil); !errors.Is(err, errAssetBound) || len(seen) != n {
		t.Errorf("a fetch past the session's budget: %v (sent: %v)", err, len(seen) != n)
	}
	assetBudget = wasBudget

	// At most so many at once, with a bounded queue: the excess is failed, never sent.
	wasSlots, wasQueue := assetSlots, assetQueue
	assetSlots, assetQueue = 1, 1
	defer func() { assetSlots, assetQueue = wasSlots, wasQueue }()
	f = newFetch()
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, _, _, err := f.get(ctx, "GET", srv.URL+"/slow", nil); done <- err }()
	}
	// Wait for the state under test: one fetch in at the page host, holding
	// the slot, and the other queued for it. Waiting only for a queued one
	// can see the first fetch on its way to the slot, and then the third
	// below queues instead of being refused.
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no fetch reached the page host")
	}
	deadline := time.Now().Add(5 * time.Second)
	for (len(f.slots) != 1 || f.waiting.Load() != 1) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(f.slots) != 1 || f.waiting.Load() != 1 {
		t.Fatalf("not one fetch in and one queued: %d in, %d queued", len(f.slots), f.waiting.Load())
	}
	// Bounded, so a regression that queues it fails here rather than hangs.
	third, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, _, _, err := f.get(third, "GET", srv.URL+"/pic.png", nil); !errors.Is(err, errAssetBound) {
		t.Errorf("a fetch past the slots and the queue: %v", err)
	}
	letGo()
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("a fetch within the bounds: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a fetch within the bounds never ended")
		}
	}
}
