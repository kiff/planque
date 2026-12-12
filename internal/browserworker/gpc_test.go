package browserworker

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/webbotauth"
)

// A session that sends Global Privacy Control (browser.Start.GPC) says so on
// every request its pages make (Sec-GPC: 1), a script's fetch, a cross-site
// frame's and the worker's own asset fetch included, and as
// navigator.globalPrivacyControl in every page and frame, which a page can't
// take back. A session without it sends neither: Chromium has no signal of
// its own. Both with the agent signing each request, as in production, and
// without it.
func TestGPCOnEveryRequestAndDocument(t *testing.T) {
	if _, err := chromePath(""); err != nil {
		t.Skip(err)
	}
	for _, signed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unsigned", true: "signed"}[signed], func(t *testing.T) { gpcOnEveryRequest(t, signed) })
	}
}

func gpcOnEveryRequest(t *testing.T, signed bool) {
	var mu sync.Mutex
	seen := map[string][]string{}   // path -> the Sec-GPC values it got
	signedSeen := map[string]bool{} // path -> whether it came signed
	read := map[string]string{}     // a report's host -> what its script read
	saw := func(r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		seen[r.Host+r.URL.Path] = append(seen[r.Host+r.URL.Path], r.Header.Get("Sec-GPC"))
		if r.Header.Get("Signature") != "" {
			signedSeen[r.Host+r.URL.Path] = true
		}
		if r.URL.Path == "/report" {
			read[r.Host] = r.URL.Query().Get("v")
		}
	}
	reported := func(key string) []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen[key]...)
	}
	shop := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		saw(r)
		switch r.URL.Path {
		case "/":
			// The page reports what its script reads, after trying to take the
			// signal back, and loads a cross-site frame and an asset.
			_, _ = w.Write([]byte(`<html><head><title>Shop</title><link rel="stylesheet" href="https://cdn.example/site.css"></head><body><h1>Shop</h1>
<script>
try { Object.defineProperty(Navigator.prototype, "globalPrivacyControl", {get: () => false}); } catch (e) {}
const v = String(navigator.globalPrivacyControl);
document.body.insertAdjacentHTML("beforeend", "<p>gpc=" + v + "</p>");
fetch("/report?v=" + v);
const f = document.createElement("iframe"); f.src = "https://frame.example/inner"; document.body.appendChild(f);
</script></body></html>`))
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer shop.Close()
	frame := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		saw(r)
		if r.URL.Path == "/inner" {
			_, _ = w.Write([]byte(`<html><body><script>fetch("/report?v=" + String(navigator.globalPrivacyControl));</script></body></html>`))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer frame.Close()
	cdn := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		saw(r)
		w.Header().Set("Content-Type", "text/css")
		_, _ = w.Write([]byte(`h1 { color: rgb(1, 2, 3); }`))
	}))
	defer cdn.Close()

	w := &Local{Options: Options{
		AllowLocal:   true,
		NavigateWait: 20 * time.Second,
		Map: map[string]string{
			"shop.example:443":  shop.Listener.Addr().String(),
			"frame.example:443": frame.Listener.Addr().String(),
			"cdn.example:443":   cdn.Listener.Addr().String(),
		},
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("169.254.170.2")}, nil
		},
	}}
	if signed {
		signer, err := webbotauth.New("https://agent.example", ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
		if err != nil {
			t.Fatal(err)
		}
		w.Agent = &Agent{Signer: signer, Token: "KIFF-agent/1", MinGap: time.Millisecond}
	}
	ctx := context.Background()
	run := func(gpc bool) string {
		mu.Lock()
		clear(seen)
		clear(read)
		mu.Unlock()
		sess, err := w.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example", "frame.example"}, PageHosts: []string{"cdn.example"}, GPC: gpc})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close(ctx)
		if _, err := sess.Open(ctx, "https://shop.example/"); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for len(reported("shop.example/report")) == 0 || len(reported("frame.example/report")) == 0 || len(reported("cdn.example/site.css")) == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("gpc=%v: the page, its frame or its asset never reported: %v", gpc, seen)
			}
			time.Sleep(100 * time.Millisecond)
		}
		p, err := sess.(browser.Looker).Look(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return p.Text
	}

	text := run(true)
	if signed {
		mu.Lock()
		if !signedSeen["shop.example/"] {
			t.Error("the agent didn't sign the page: the signed path wasn't the one run")
		}
		mu.Unlock()
	}
	for _, key := range []string{"shop.example/", "shop.example/report", "frame.example/inner", "frame.example/report", "cdn.example/site.css"} {
		for _, v := range reported(key) {
			if v != "1" {
				t.Errorf("with GPC, %s carried Sec-GPC %q, want 1", key, v)
			}
		}
	}
	if !strings.Contains(text, "gpc=true") {
		t.Errorf("with GPC, the page read navigator.globalPrivacyControl as not true, even after trying to take it back: %q", text)
	}
	mu.Lock()
	if read["shop.example"] != "true" || read["frame.example"] != "true" {
		t.Errorf("with GPC, navigator.globalPrivacyControl read %q in the page and %q in the cross-site frame, want true in both", read["shop.example"], read["frame.example"])
	}
	mu.Unlock()

	text = run(false)
	for _, key := range []string{"shop.example/", "shop.example/report", "frame.example/inner", "frame.example/report", "cdn.example/site.css"} {
		for _, v := range reported(key) {
			if v != "" {
				t.Errorf("without GPC, %s carried Sec-GPC %q", key, v)
			}
		}
	}
	if strings.Contains(text, "gpc=true") {
		t.Errorf("without GPC, the page read navigator.globalPrivacyControl as true: %q", text)
	}
	mu.Lock()
	defer mu.Unlock()
	if read["shop.example"] == "true" || read["frame.example"] == "true" {
		t.Errorf("without GPC, navigator.globalPrivacyControl read %q in the page and %q in the frame", read["shop.example"], read["frame.example"])
	}
}

// The header is the person's: a page's own Sec-GPC is replaced, never kept
// beside it, with or without the agent's signature.
func TestWithGPCReplacesThePagesOwn(t *testing.T) {
	got := gpcHeaders(map[string]string{"Accept": "text/html", "sec-gpc": "0"})
	var gpc []string
	for _, h := range got {
		if strings.EqualFold(h["name"], "Sec-GPC") {
			gpc = append(gpc, h["value"])
		}
	}
	if len(gpc) != 1 || gpc[0] != "1" {
		t.Fatalf("Sec-GPC values %v, want exactly [1]", gpc)
	}
	signed := signedHeaders(withGPC(map[string]string{"Sec-GPC": "0"}), map[string]string{"Signature": "sig"})
	n := 0
	for _, h := range signed {
		if strings.EqualFold(h["name"], "Sec-GPC") {
			n++
			if h["value"] != "1" {
				t.Fatalf("signed Sec-GPC %q", h["value"])
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d Sec-GPC headers on a signed request", n)
	}
}

// The choice crosses the wire: planque's Client.Start with GPC reaches the
// worker's session with it on, and one without reaches it with it off.
// Neither end's own test would see the field lost between them.
func TestGPCCrossesFromPlanquesClientToTheWorkersSession(t *testing.T) {
	b := &fakes.Browser{}
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: b, KeySHA256: hex.EncodeToString(sum[:]), Idle: time.Minute}
	api := httptest.NewServer(srv.Handler())
	defer api.Close()
	defer srv.Shutdown(context.Background())
	c := &browser.Client{URL: api.URL, Key: "worker-key"}
	ctx := context.Background()
	for _, gpc := range []bool{true, false} {
		sess, err := c.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example"}, GPC: gpc})
		if err != nil {
			t.Fatal(err)
		}
		sess.Close(ctx)
	}
	if len(b.StartedGPC) != 2 || !b.StartedGPC[0] || b.StartedGPC[1] {
		t.Fatalf("the worker's sessions started with %v, want [true false]", b.StartedGPC)
	}
}
