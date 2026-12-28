package browserworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// asksByPost is a page that asks the address at for its figure by a POST once
// it has loaded, as a site's own list or table of rates does.
func asksByPost(at string) string {
	return `<p>Rate</p><p id=v></p><input aria-label="Name" id=n><button type=button id=b onclick="">More</button><script>
const ask = () => fetch('` + at + `', {method: 'POST', body: JSON.stringify({page: 1})}).then((r) => r.text()).then((t) => { v.textContent = t }, () => { v.textContent = 'refused' })
addEventListener('load', ask)</script>`
}

func (r *fenceRig) open(t *testing.T, address string) browser.Page {
	t.Helper()
	p, err := r.sess.Open(context.Background(), address)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// refFor is the ref of the page's field or button with a label.
func refFor(t *testing.T, p browser.Page, label string) string {
	t.Helper()
	for _, f := range p.Fields {
		if f.Label == label {
			return f.Ref
		}
	}
	for _, l := range p.Controls {
		if l.Label == label {
			return l.Ref
		}
	}
	t.Fatalf("the page has no %q: %+v", label, p)
	return ""
}

// A page that draws its figures by a POST to its own site is read with them:
// nobody did anything there yet.
func TestAPageThatAsksItsOwnSiteByAPostIsReadWhole(t *testing.T) {
	r := newFenceRigOn(t, worker(t))
	r.page.Store(asksByPost("/figure?after=600"))
	for n := 1; n <= 2; n++ {
		p := r.open(t, "https://shop.example/p")
		if !strings.Contains(p.Text, "5.0921") {
			t.Fatalf("open %d: the page was read without its figure: %q", n, p.Text)
		}
		if got := r.sent("shop.example /figure"); got != n || p.Short {
			t.Fatalf("open %d: the page's own request arrived %d times", n, got)
		}
	}
}

// From the first act on a site its pages' POSTs are held, on the page that's
// open and on each one after it: what was typed can be kept by the page, and
// a send that was refused can be tried again as the next page opens.
func TestAfterAnActASitesOwnPostsAreHeld(t *testing.T) {
	for name, act := range map[string]func(t *testing.T, r *fenceRig, p browser.Page){
		"typed": func(t *testing.T, r *fenceRig, p browser.Page) {
			if _, err := r.sess.Do(context.Background(), browser.Step{Fill: refFor(t, p, "Name"), Value: "Ana"}); err != nil {
				t.Fatal(err)
			}
		},
		"clicked": func(t *testing.T, r *fenceRig, p browser.Page) {
			_, _ = r.sess.Do(context.Background(), browser.Step{Click: refFor(t, p, "More")})
		},
		"by hand": func(t *testing.T, r *fenceRig, _ browser.Page) {
			if err := r.sess.Input(context.Background(), browser.Input{Kind: "type", Text: "Ana"}); err != nil {
				t.Fatal(err)
			}
			r.sess.fence.arm()
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFenceRigOn(t, worker(t))
			// The page keeps what was typed, and a send that didn't go.
			r.page.Store(asksByPost("/figure?after=0") + `<script>
n.addEventListener('input', () => localStorage.setItem('kept', n.value))
b.addEventListener('click', () => { localStorage.setItem('kept', 'click'); fetch('/order', {method: 'POST', body: 'click'}) })
if (localStorage.getItem('kept')) fetch('/order', {method: 'POST', body: localStorage.getItem('kept')})</script>`)
			p := r.open(t, "https://shop.example/p")
			if r.sent("shop.example /figure") != 1 {
				t.Fatalf("the page's own request didn't go before the act: %q", p.Text)
			}
			act(t, r, p)
			// What a step set off is the step's to say, and not the page's.
			if b, err := r.sess.ReadPage(context.Background(), browser.TreeRequest{}); err != nil || strings.Contains(string(b), `"short"`) {
				t.Fatalf("the page is said to lack what a step asked for: %v %s", err, b)
			}
			p = r.open(t, "https://shop.example/p")
			time.Sleep(300 * time.Millisecond)
			if got := r.sent("shop.example /order"); got != 0 {
				t.Fatalf("what the page kept was sent %d times by itself", got)
			}
			if got := r.sent("shop.example /figure"); got != 1 || strings.Contains(p.Text, "5.0921") {
				t.Fatalf("the site's own POST went on after an act there: %d, %q", got, p.Text)
			}
			b, err := r.sess.ReadPage(context.Background(), browser.TreeRequest{})
			if !p.Short || err != nil || !strings.Contains(string(b), `"short":true`) {
				t.Fatalf("the page isn't said to lack what it asked for: %v, %v %s", p.Short, err, b)
			}
			r.page.Store(`<p>Nothing to ask for</p>`)
			if p = r.open(t, "https://shop.example/p"); p.Short {
				t.Fatal("a page that asked for nothing is said to lack something")
			}
		})
	}
}

// A site that the agent opens by itself after an act somewhere else is one
// where nothing was done yet.
func TestAnotherSiteOpenedAfterAnActAsksItsOwn(t *testing.T) {
	r := newFenceRigOn(t, worker(t))
	r.page.Store(asksByPost("/figure?after=0"))
	p := r.open(t, "https://shop.example/p")
	if _, err := r.sess.Do(context.Background(), browser.Step{Fill: refFor(t, p, "Name"), Value: "Ana"}); err != nil {
		t.Fatal(err)
	}
	p = r.open(t, "https://other.example/p")
	if got := r.sent("other.example /figure"); got != 1 || !strings.Contains(p.Text, "5.0921") || p.Short {
		t.Fatalf("the other site's own POST went %d times, %q, short %v", got, p.Text, p.Short)
	}
}

// What was typed on one site never goes to the next one by itself: what the
// first page sends there as it goes comes once the second is open, where
// nobody did anything yet. The second page's own request still goes.
func TestAPageThatGoesSendsNothingToTheNextSite(t *testing.T) {
	const to = "'https://other.example/order'"
	for how, send := range map[string]string{
		"fetch":     "fetch(" + to + ", {method: 'POST', mode: 'no-cors', body: n.value})",
		"keepalive": "fetch(" + to + ", {method: 'POST', mode: 'no-cors', keepalive: true, body: n.value})",
		"xhr":       "const x = new XMLHttpRequest(); x.open('POST', " + to + "); x.send(n.value)",
		"beacon":    "navigator.sendBeacon(" + to + ", n.value)",
	} {
		for _, when := range []string{"pagehide", "visibilitychange", "unload"} {
			t.Run(how+" at "+when, func(t *testing.T) {
				r := newFenceRigOn(t, worker(t))
				on := "window"
				if when == "visibilitychange" {
					on = "document"
				}
				r.page.Store(asksByPost("/figure?after=0") + `<script>
if (location.host === 'shop.example') ` + on + `.addEventListener('` + when + `', () => { ` + send + ` })</script>`)
				p := r.open(t, "https://shop.example/p")
				if _, err := r.sess.Do(context.Background(), browser.Step{Fill: refFor(t, p, "Name"), Value: "Ana"}); err != nil {
					t.Fatal(err)
				}
				p = r.open(t, "https://other.example/p")
				time.Sleep(300 * time.Millisecond)
				if got := r.sent("other.example /order"); got != 0 {
					t.Fatalf("what was typed on the first site arrived at the second %d times", got)
				}
				if got := r.sent("other.example /figure"); got != 1 || !strings.Contains(p.Text, "5.0921") || p.Short {
					t.Fatalf("the second site's own POST went %d times, %q, short %v", got, p.Text, p.Short)
				}
			})
		}
	}
}

// A POST to another site, one from a frame, a beacon and a form's submit are
// the fence's from the start.
func TestOnlyThePagesOwnScriptAsksItsOwnSite(t *testing.T) {
	for name, html := range map[string]string{
		"another site":  asksByPost("https://api.example/figure?after=0"),
		"a beacon":      `<p>Rate</p><script>addEventListener('load', () => navigator.sendBeacon('/figure', 'x'))</script>`,
		"a frame":       `<p>Rate</p><iframe srcdoc="<script>fetch('https://shop.example/figure', {method: 'POST', body: 'x'})</script>"></iframe>`,
		"a form's send": `<form id=x method=post action="/submit"><input name=q value=1></form><script>addEventListener('load', () => x.submit())</script>`,
		"another verb":  `<p>Rate</p><script>addEventListener('load', () => fetch('/figure', {method: 'PUT', body: 'x'}))</script>`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newFenceRigOn(t, worker(t))
			r.page.Store(html)
			// Its own words say why a request was held, and they'd be wrong here.
			if p, _ := r.sess.Open(context.Background(), "https://shop.example/p"); p.Short {
				t.Error("the page is said to have asked its own site")
			}
			time.Sleep(300 * time.Millisecond)
			if got := r.total(); got != 0 {
				t.Fatalf("%d sends arrived: %v", got, r.arrived)
			}
		})
	}
}

// Where something was done is kept by site: its other hosts count with it, a
// page that an act led to counts too, and one that's opened by its address on
// another site doesn't.
func TestWhereSomethingWasDone(t *testing.T) {
	c := &chrome{}
	at := func(address string) { c.acts.arrived(tabPage{ID: "tab", URL: address}) }
	untouched := func() bool { _, ok := c.untouched("tab"); return ok }
	c.opening()
	at("https://www.shop.example/p")
	if !untouched() {
		t.Fatal("a page nobody touched counts as acted on")
	}
	c.acted()
	if untouched() {
		t.Fatal("the page that was acted on counts as untouched")
	}
	at("https://pay.example.org/new?from=shop")
	if untouched() {
		t.Fatal("a page that an act led to counts as untouched")
	}
	c.opening()
	at("https://rates.example.net/")
	if !untouched() {
		t.Fatal("a page of another site, opened by its address, counts as acted on")
	}
	for _, address := range []string{"https://orders.shop.example/", "https://example.org/"} {
		c.opening()
		at(address)
		if untouched() {
			t.Fatalf("%s: a site that was acted on counts as untouched", address)
		}
	}
	at("about:blank")
	if untouched() {
		t.Fatal("a page with no site counts as untouched")
	}
	at("https://rates.example.net/")
	if _, ok := c.untouched("another tab"); ok {
		t.Fatal("another tab's page was taken for this one's")
	}
}

func TestSiteOf(t *testing.T) {
	for address, want := range map[string]string{
		"https://www.shop.co.uk/a": "shop.co.uk", "https://Shop.co.uk.": "shop.co.uk",
		"https://127.0.0.1:8443/": "127.0.0.1", "https://localhost/": "localhost", "about:blank": "",
	} {
		u, err := url.Parse(address)
		if err != nil || siteOf(u) != want {
			t.Errorf("siteOf(%s) = %q, want %q (%v)", address, siteOf(u), want, err)
		}
	}
}

// Which of a page's requests are its own: each case but the first differs
// from it in one thing.
func TestWhichRequestIsThePagesOwn(t *testing.T) {
	on := func(page string, sites ...string) *session {
		s := &session{target: "tab", c: &chrome{}}
		s.fence.init(sites, nil, false)
		s.c.acts.arrived(tabPage{ID: "tab", URL: page})
		return s
	}
	post := func(to string) requestPaused {
		p := requestPaused{ResourceType: "Fetch", FrameID: "tab"}
		p.Request.Method, p.Request.URL = "POST", to
		p.Request.Headers = map[string]string{"Origin": "https://www.shop.example"}
		return p
	}
	const page, to = "https://www.shop.example/p", "https://api.shop.example/rows"
	from := func(origin string) bool {
		p := post(to)
		p.Request.Headers = map[string]string{"origin": origin}
		return on(page, "shop.example", "other.example").pagesOwn(p)
	}
	if !from("https://api.shop.example") {
		t.Fatal("a request from another host of the page's site isn't its own")
	}
	if s := on(page, "shop.example"); !s.pagesOwn(post(to)) {
		t.Fatal("the page's own request isn't its own")
	}
	if s := on(page); !s.pagesOwn(post(to)) {
		t.Fatal("the page's own request isn't its own in a session with no list of sites")
	}
	for name, own := range map[string]func() bool{
		"no scheme of the page's": func() bool { return on(page, "shop.example").pagesOwn(post("http://api.shop.example/rows")) },
		"another site": func() bool {
			return on(page, "shop.example", "other.example").pagesOwn(post("https://other.example/rows"))
		},
		"a host off the list":           func() bool { return on(page, "www.shop.example").pagesOwn(post(to)) },
		"a payment host":                func() bool { return on("https://checkout.stripe.com/p").pagesOwn(post("https://api.stripe.com/rows")) },
		"a health check":                func() bool { s := on(page, "shop.example"); s.health = true; return s.pagesOwn(post(to)) },
		"from another site's page":      func() bool { return from("https://other.example") },
		"from the site's plain address": func() bool { return from("http://www.shop.example") },
		"from a page with no origin":    func() bool { return from("null") },
		"from nobody it names": func() bool {
			p := post(to)
			p.Request.Headers = map[string]string{"Referer": page}
			return on(page, "shop.example").pagesOwn(p)
		},
		"no page yet": func() bool { return on("about:blank", "shop.example").pagesOwn(post(to)) },
		"a frame's": func() bool {
			p := post(to)
			p.FrameID = "frame"
			return on(page, "shop.example").pagesOwn(p)
		},
		"a page's load": func() bool {
			p := post(to)
			p.ResourceType = "Document"
			return on(page, "shop.example").pagesOwn(p)
		},
		"a beacon": func() bool {
			p := post(to)
			p.ResourceType = "Ping"
			return on(page, "shop.example").pagesOwn(p)
		},
		"another verb": func() bool {
			p := post(to)
			p.Request.Method = "DELETE"
			return on(page, "shop.example").pagesOwn(p)
		},
	} {
		if own() {
			t.Errorf("%s counts as the page's own", name)
		}
	}
}

// A view act opens or folds a part of the page, and it's an act there: what
// the page asks its site for by a POST after it is held.
func TestAViewActIsAnActOnItsSite(t *testing.T) {
	r := newViewRig(t)
	r.act(t, `<ul><li><span>Pens</span></li></ul><button id="t" type="button" aria-expanded="false" aria-controls="more" onclick="more.hidden = false; setTimeout(() => fetch('/rows', {method: 'POST', body: 'x'}), 600)">Show more</button><ul id="more" hidden><li>More</li></ul>`, "#t", "")
	time.Sleep(time.Second)
	if n := r.shopSends.Load(); n != 0 {
		t.Fatalf("a POST after a view act went on: %d", n)
	}
}

// A site that a kept sign-in is for is held from the session's start, and the
// read says so. Another site isn't, nor one whose kept cookies are nobody's
// sign-in.
func TestAKeptSignInsSiteIsHeldFromTheStart(t *testing.T) {
	w := worker(t)
	r := newFenceRigOn(t, w)
	r.page.Store(asksByPost("/figure"))
	_, _ = r.sess.Close(context.Background())
	// Asked as planque asks it: by its client, over the worker's own API.
	sum := sha256.Sum256([]byte("worker-key"))
	srv := &Server{Local: w, KeySHA256: hex.EncodeToString(sum[:])}
	api := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { api.Close(); srv.Shutdown(context.Background()) })
	planque := &browser.Client{URL: api.URL, Key: "worker-key"}
	kept := func(domain string) []byte {
		return []byte(`{"cookies":[{"name":"sid","value":"1","domain":"` + domain + `","path":"/","secure":true}]}`)
	}
	for name, c := range map[string]struct {
		start browser.Start
		host  string
		goes  int
	}{
		"the sign-in's site":           {browser.Start{State: kept(".shop.example")}, "shop.example", 0},
		"kept by another host of it":   {browser.Start{State: kept("www.shop.example")}, "shop.example", 0},
		"another site":                 {browser.Start{State: kept(".shop.example")}, "other.example", 1},
		"cookies that are nobody's":    {browser.Start{State: kept(".shop.example"), NoSignIn: true}, "shop.example", 1},
		"a state with no cookie in it": {browser.Start{State: []byte(`{"cookies":[]}`)}, "shop.example", 1},
	} {
		t.Run(name, func(t *testing.T) {
			c.start.Grant, c.start.Sites = "grt_test", []string{"shop.example", "other.example"}
			s, err := planque.Start(context.Background(), c.start)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _, _ = s.Close(context.Background()) }()
			before := r.sent(c.host + " /figure")
			p, err := s.Open(context.Background(), "https://"+c.host+"/p")
			if err != nil {
				t.Fatal(err)
			}
			if got := r.sent(c.host+" /figure") - before; got != c.goes || p.Short != (c.goes == 0) {
				t.Fatalf("the page's own POST arrived %d times, want %d; short %v", got, c.goes, p.Short)
			}
		})
	}
}
