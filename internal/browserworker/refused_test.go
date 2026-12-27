package browserworker

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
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

// The deployed fake shop's newsletter page, in a real browser under the
// shop's own policy: "Leave the list" is a get form of hidden fields only,
// so it takes no mark, and "Find" has a search field, so it keeps its get
// mark. It's the page a live read of the hosted browser opens.
func TestTheFakeShopsNewsletterMarksOnlyTheFormThatShowsAField(t *testing.T) {
	w := worker(t)
	_, h := fakes.NewShopHandler()
	// Over https on a host of its own, as the deployed shop is: a mark's
	// action is an https address.
	srv := httptest.NewTLSServer(h)
	defer srv.Close()
	w.Options.Map = map[string]string{"shop.example:443": srv.Listener.Addr().String()}
	w.Options.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("169.254.170.2")}, nil
	}
	ctx := context.Background()
	sess, err := w.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, "https://shop.example/newsletter")
	if err != nil {
		t.Fatal(err)
	}
	leave, find := find(p.Controls, "Leave the list"), find(p.Controls, "Find")
	if leave == nil || find == nil {
		t.Fatalf("controls %+v, page %+v", p.Controls, p)
	}
	if leave.Form == nil || !reflect.DeepEqual(*leave.Form, browser.FormMark{Host: "https://shop.example"}) {
		t.Errorf("Leave the list, of hidden fields only, has the mark %+v, want its host and nothing else", leave.Form)
	}
	// The mark names what the form can send, its one search field, q, and that it's a search.
	want := browser.FormMark{Method: "get", Action: "https://shop.example/newsletter/find", Enctype: browser.FormURLEncoded, Fields: map[string]int{"q": 1}, Search: true}
	if find.Form == nil || !find.Form.Same(want) {
		t.Errorf("Find, with a search field, has the mark %+v, want %+v", find.Form, want)
	}
}

// The deployed fake shop's shown-password sign-in, in a real browser under
// the shop's own policy: its button really turns both fields to text, and
// the read after it still gives neither value, nor either in the page's
// text. "Memorable word" has no password word in its id, name or label, so
// only the mark of a field once drawn as a password hides it. It's the page
// a live read of the hosted browser opens.
func TestTheFakeShopsShownPasswordIsNeverRead(t *testing.T) {
	w := worker(t)
	_, h := fakes.NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, srv.URL+"/login/shown")
	if err != nil {
		t.Fatal(err)
	}
	f, m, show := find(p.Fields, "Password"), find(p.Fields, "Memorable word"), find(p.Controls, "Show password")
	if f == nil || m == nil || show == nil || f.Kind != "password" || f.Value != "" || m.Kind != "password" || m.Value != "" {
		t.Fatalf("before: fields %+v %+v, button %+v", f, m, show)
	}
	if p, err = sess.Do(ctx, browser.Step{Click: show.Ref}); err != nil {
		t.Fatal(err)
	}
	// The button ran under the policy: the field is text now.
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	s := sess.(*session)
	if err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": `document.getElementById("pass").type + " " + document.getElementById("memo").type`, "returnByValue": true}, &ev); err != nil || ev.Result.Value != "text text" {
		t.Fatalf("the button didn't show both fields: types %q, %v", ev.Result.Value, err)
	}
	f, m = find(p.Fields, "Password"), find(p.Fields, "Memorable word")
	if f == nil || m == nil || f.Kind != "password" || f.Value != "" || m.Kind != "password" || m.Value != "" ||
		strings.Contains(p.Text, "hunter2") || strings.Contains(p.Text, "bluepen7") {
		t.Fatalf("after: fields %+v %+v, text %q", f, m, p.Text)
	}
	if p, err = s.Look(ctx); err != nil {
		t.Fatal(err)
	}
	f, m = find(p.Fields, "Password"), find(p.Fields, "Memorable word")
	if f == nil || m == nil || f.Value != "" || m.Value != "" || strings.Contains(p.Text, "hunter2") || strings.Contains(p.Text, "bluepen7") {
		t.Fatalf("a look after: fields %+v %+v, text %q", f, m, p.Text)
	}
}
