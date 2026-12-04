package browserworker

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// The proxy remembers a refused host that serves only a challenge (a captcha
// or a bot check) until a new page starts; any other refused host isn't one.
func TestTheProxyRemembersAChallengeItRefused(t *testing.T) {
	p := &Proxy{Sites: []string{"shop.example"}}
	addr, err := p.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if status := connect(t, addr, "other.example:443"); !strings.Contains(status, "403") || p.Challenge() != "" {
		t.Fatalf("another host: %s, challenge %q", status, p.Challenge())
	}
	if status := connect(t, addr, "newassets.hcaptcha.com:443"); !strings.Contains(status, "403") || p.Challenge() != browser.RefusedCaptcha {
		t.Fatalf("a captcha's host: %s, challenge %q", status, p.Challenge())
	}
	p.ResetChallenge()
	if p.Challenge() != "" {
		t.Fatal("not reset")
	}
}

// What says a site refused the browser, as the page read sees it: a challenge
// the proxy refused, a request that is a challenge by its path, a 401, 403
// or 429 to the page itself, or a 2xx page with nothing on it. A new main
// document starts clean, and another target's events count for nothing.
func TestTheWorkerReadsWhetherASiteRefusedIt(t *testing.T) {
	s := &session{sid: "S", target: "T", proxy: &Proxy{}}
	ev := func(sid, method string, params map[string]any) {
		raw, _ := json.Marshal(params)
		s.watchRefusals(cdpMessage{SessionID: sid, Method: method, Params: raw})
	}
	nav := func() {
		ev("S", "Network.requestWillBeSent", map[string]any{"type": "Document", "frameId": "T", "request": map[string]any{"url": "https://shop.example/"}})
	}
	status := func(code int) {
		ev("S", "Network.responseReceived", map[string]any{"type": "Document", "frameId": "T", "response": map[string]any{"status": code}})
	}
	full := browser.Page{URL: "https://shop.example/", Text: "Blue pen"}
	empty := browser.Page{URL: "https://shop.example/"}

	nav()
	status(200)
	if got := s.refusedNow(full); got != "" {
		t.Fatalf("a page that answered: %q", got)
	}
	if got := s.refusedNow(empty); got != browser.RefusedEmpty {
		t.Fatalf("an empty 2xx page: %q", got)
	}
	for _, code := range []int{401, 403, 429} {
		nav()
		status(code)
		if got := s.refusedNow(full); got != browser.RefusedDenied {
			t.Fatalf("%d: %q", code, got)
		}
	}
	nav()
	status(404)
	if got := s.refusedNow(empty); got != "" {
		t.Fatalf("a 404 is the site's page, not a refusal: %q", got)
	}
	for url, want := range map[string]string{
		"https://shop.example/cdn-cgi/challenge-platform/h/b/orchestrate": browser.RefusedBotCheck,
		"https://www.google.com/recaptcha/api.js":                         browser.RefusedCaptcha,
		"https://js.datadome.co/tags.js":                                  browser.RefusedBotCheck,
	} {
		nav()
		status(200)
		ev("S", "Network.requestWillBeSent", map[string]any{"type": "Script", "frameId": "T", "request": map[string]any{"url": url}})
		if got := s.refusedNow(full); got != want {
			t.Fatalf("%s: %q, want %q", url, got, want)
		}
	}
	// The proxy's refused challenge counts until the next page starts.
	nav()
	status(200)
	s.proxy.challenge.Store(browser.RefusedCaptcha)
	if got := s.refusedNow(full); got != browser.RefusedCaptcha {
		t.Fatalf("the proxy's challenge: %q", got)
	}
	nav()
	status(200)
	if got := s.refusedNow(full); got != "" {
		t.Fatalf("a new page didn't start clean: %q", got)
	}
	// Another session's or frame's events count for nothing.
	ev("X", "Network.responseReceived", map[string]any{"type": "Document", "frameId": "T", "response": map[string]any{"status": 403}})
	ev("S", "Network.responseReceived", map[string]any{"type": "Document", "frameId": "child", "response": map[string]any{"status": 403}})
	if got := s.refusedNow(full); got != "" {
		t.Fatalf("another session's or frame's answer counted: %q", got)
	}
}

// The first challenge the proxy refused since a page started names it, as
// browser.RefusedOf reads a page's loads.
func TestTheProxyKeepsTheFirstChallenge(t *testing.T) {
	p := &Proxy{Sites: []string{"shop.example"}}
	addr, err := p.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	connect(t, addr, "js.datadome.co:443")
	connect(t, addr, "newassets.hcaptcha.com:443")
	if got := p.Challenge(); got != browser.RefusedBotCheck {
		t.Fatalf("first a bot check, then a captcha: %q", got)
	}
	p.ResetChallenge()
	connect(t, addr, "newassets.hcaptcha.com:443")
	if got := p.Challenge(); got != browser.RefusedCaptcha {
		t.Fatalf("after a reset: %q", got)
	}
}

// The hosted browser's own walk of kiff/tafs vectors/page-refused.json (the
// copy in internal/browser/testdata, whose hash that package checks): each
// page, its loads as requests in order after the document, reads as refused
// exactly as the vector says.
func TestTheWorkerReadsEachPageOfTheVector(t *testing.T) {
	raw, err := os.ReadFile("../browser/testdata/page-refused.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Cases []struct {
			Name string `json:"name"`
			Page struct {
				Status int      `json:"status"`
				Loads  []string `json:"loads"`
				Empty  bool     `json:"empty"`
			} `json:"page"`
			Expect struct {
				Refused string `json:"refused"`
			} `json:"expect"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Cases) == 0 {
		t.Fatalf("the vector: %v, %d cases", err, len(v.Cases))
	}
	s := &session{sid: "S", target: "T", proxy: &Proxy{}}
	ev := func(method string, params map[string]any) {
		b, _ := json.Marshal(params)
		s.watchRefusals(cdpMessage{SessionID: "S", Method: method, Params: b})
	}
	for _, c := range v.Cases {
		for i, u := range c.Page.Loads {
			kind := "Script"
			if i == 0 {
				kind = "Document"
			}
			ev("Network.requestWillBeSent", map[string]any{"type": kind, "frameId": "T", "request": map[string]any{"url": u}})
			if i == 0 && c.Page.Status != 0 {
				ev("Network.responseReceived", map[string]any{"type": "Document", "frameId": "T", "response": map[string]any{"status": c.Page.Status}})
			}
		}
		page := browser.Page{URL: "https://shop.example/", Text: "Blue pen"}
		if c.Page.Empty {
			page = browser.Page{URL: "https://shop.example/"}
		}
		if got := s.refusedNow(page); got != c.Expect.Refused {
			t.Errorf("%s: %q, want %q", c.Name, got, c.Expect.Refused)
		}
	}
}

// The fake shop's refused pages read as the refusals they stand for, in a
// real browser: /refused as denied (a 403), /refused/empty as empty (a 200
// with nothing on it), and its own pages as no refusal.
func TestTheFakeShopsRefusedPagesReadAsRefused(t *testing.T) {
	w := worker(t)
	s := fakes.NewShop()
	defer s.Close()
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s.Server))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	for path, want := range map[string]string{"/refused": browser.RefusedDenied, "/refused/empty": browser.RefusedEmpty, "/item/pen": ""} {
		p, err := sess.Open(ctx, s.URL+path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if p.Refused != want {
			t.Errorf("%s: refused %q, want %q", path, p.Refused, want)
		}
	}
}
