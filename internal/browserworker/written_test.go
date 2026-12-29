package browserworker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// writtenRig is a session on two made-up sites, whose page /p is html. What
// its script asks for is answered by its path.
func writtenRig(t *testing.T, html string, from browser.Start, kept []byte) browser.Session {
	t.Helper()
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		text := func(s string) { w.Header().Set("Content-Type", "text/plain"); fmt.Fprint(w, s) }
		switch r.URL.Path {
		case "/p":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<!doctype html><title>Weather</title><p>Weather</p>"+html)
		case "/regions": // what any visitor gets
			text("130000 Tokyo, 140000 Kanagawa")
		case "/mine", "/header": // what this visitor gets
			text("your code is 130000")
		case "/private":
			w.Header().Set("Cache-Control", "private, max-age=5")
			text("your code is 130000")
		case "/cookie":
			http.SetCookie(w, &http.Cookie{Name: "seen", Value: "1", Path: "/cookie"})
			text("your code is 130000")
		case "/moved":
			http.Redirect(w, r, "/regions?code=130000", http.StatusFound)
		case "/back":
			http.Redirect(w, r, "/p?code=130000", http.StatusFound)
		case "/in":
			http.Redirect(w, r, "/via?code=130000", http.StatusFound)
		case "/via":
			http.Redirect(w, r, "/p", http.StatusFound)
		case "/worker.js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, "postMessage('130000')")
		case "/passes-on": // a frame of the site's own that another site's frame writes to
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<iframe src="https://login.other.example/frame"></iframe><script>addEventListener('message', e => parent.took(e.data))</script>`)
		case "/frame":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<script>parent.postMessage('130000', '*')</script>")
		case "/start":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>Start</title><meta name=referrer content=no-referrer><button type=button onclick="history.replaceState(null, '', '/start?code=130000'); location = '/p'">Go on</button>`)
		default:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<title>Page</title><p>A page</p>")
		}
	})
	shop, other := httptest.NewTLSServer(serve), httptest.NewTLSServer(serve)
	t.Cleanup(shop.Close)
	t.Cleanup(other.Close)
	l := worker(t)
	l.Map = map[string]string{"weather.example:443": shop.Listener.Addr().String(), "login.other.example:443": other.Listener.Addr().String()}
	l.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("169.254.170.2")}, nil
	}
	from.Grant, from.State = "grt_test", kept
	sess, err := l.Start(t.Context(), from)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = sess.Close(context.Background()) })
	return sess
}

const (
	weather = "https://weather.example/p"
	// shows is a page that keeps in its address the region it shows.
	shows = `<script>addEventListener('load', () => { location.hash = 'area_type=offices&area_code=130000'; })</script>`
)

// A pair of an address is said to be its page's own only where nothing says
// that the value came to the browser from elsewhere.
func TestWhatAPageWroteInItsAddress(t *testing.T) {
	writes := func(before string) string {
		return `<script>addEventListener('load', async () => { ` + before + `; history.replaceState(null, '', '/p?area_code=130000'); })</script>`
	}
	press := func(label string) browser.Step { return browser.Step{Click: label} }
	for name, c := range map[string]struct {
		html, open string
		steps      []browser.Step
		kept       string
		wrote      bool
	}{
		"a region it shows, after its #":         {html: shows, wrote: true},
		"a region it shows, in its query":        {html: writes(""), wrote: true},
		"a region from a list that anybody gets": {html: writes("await (await fetch('/regions')).text()"), wrote: true},
		"a region that's pressed": {html: `<button type=button onclick="history.pushState(null, '', '/p?area_code=130000')">Tokyo</button>`,
			steps: []browser.Step{press("Tokyo")}, wrote: true},
		"a region that's picked": {html: `<label>Region <select id=r onchange="location.hash = 'area_code=' + this.value"><option value="">None<option value=130000>Tokyo</select></label>`,
			steps: []browser.Step{{Select: "Region", Option: "Tokyo"}}, wrote: true},

		"it came with the load":                {open: "/p?area_code=130000"},
		"it was moved from the query to the #": {open: "/p?code=130000", html: `<script>history.replaceState(null, '', '/p#area_code=130000')</script>`},
		"a redirect brought it":                {open: "/back", html: `<script>history.replaceState(null, '', '/p#area_code=130000')</script>`},
		"a redirect on the way had it":         {open: "/in", html: shows},
		"the page before had it": {open: "/start", html: `<script>history.replaceState(null, '', '/p#area_code=130000')</script>`,
			steps: []browser.Step{press("Go on")}},
		"a frame's address has it":        {html: `<iframe src="/x?code=130000"></iframe>` + writes("")},
		"typed before it":                 {html: `<label>Code <input id=c oninput="history.replaceState(null, '', '/p?area_code=130000')"></label>`, steps: []browser.Step{{Fill: "Code", Value: "130000"}}},
		"typed after it":                  {html: `<label>Name <input></label>` + shows, steps: []browser.Step{{Fill: "Name", Value: "Ana"}}},
		"somebody is signed in there":     {html: `<script>addEventListener('load', () => { location.hash = 'area_code=13' + '0000'; })</script>`, kept: `{"cookies":[{"name":"sid","value":"x","domain":"weather.example","path":"/","secure":true}]}`},
		"asked for with a cookie":         {html: writes("document.cookie = 'v=1; path=/mine'; await (await fetch('/mine')).text()")},
		"asked for with its own header":   {html: writes("await (await fetch('/header', {headers: {'X-Device': '1'}})).text()")},
		"asked for by a post":             {html: writes("await (await fetch('/mine', {method: 'POST'})).text()")},
		"answered for one visitor":        {html: writes("await (await fetch('/private')).text()")},
		"answered with a cookie":          {html: writes("await (await fetch('/cookie')).text()")},
		"its request was sent on":         {html: writes("await fetch('/moved')")},
		"equal to a cookie":               {html: writes("document.cookie = 'code=130000'")},
		"kept by the page":                {html: writes("sessionStorage.setItem('c', JSON.stringify({code: '130000'}))")},
		"kept, and taken away at once":    {html: writes("localStorage.setItem('c', '130000')") + `<script>addEventListener('hashchange', () => 0)</script>`},
		"kept in a database":              {html: writes("await new Promise(r => { indexedDB.open('d').onsuccess = r })")},
		"another site's frame sent it":    {html: `<iframe src="https://login.other.example/frame"></iframe><script>addEventListener('message', e => { history.replaceState(null, '', '/p?area_code=' + e.data) })</script>`},
		"a frame of its own passed it on": {html: `<script>function took(v) { history.replaceState(null, '', '/p?area_code=' + v) }</script><iframe src="/passes-on"></iframe>`},
		"another site's window sent it": {html: `<button type=button onclick="window.open('https://login.other.example/x'); history.replaceState(null, '', '/p?area_code=130000')">Tokyo</button>`,
			steps: []browser.Step{press("Tokyo")}},
		"its worker sent it":     {html: `<script>new Worker('/worker.js').onmessage = e => history.replaceState(null, '', '/p?area_code=' + e.data)</script>`},
		"a link has it hidden":   {html: `<a href="https://login.other.example/x?access_token=130000">In</a>` + shows},
		"beside it, it's hidden": {open: "/p?token=7", html: `<script>history.replaceState(null, '', '/p?token=7#area_code=7')</script>`},
	} {
		t.Run(name, func(t *testing.T) {
			var kept []byte
			if c.kept != "" {
				kept = []byte(c.kept)
			}
			html := c.html
			sess := writtenRig(t, html, browser.Start{}, kept)
			open := strings.TrimSuffix(weather, "/p") + "/p"
			if c.open != "" {
				open = strings.TrimSuffix(weather, "/p") + c.open
			}
			p, err := sess.Open(t.Context(), open)
			if err != nil {
				t.Fatal(err)
			}
			for _, step := range c.steps {
				step.Click, step.Select, step.Fill = refTo(t, p, step.Click), refTo(t, p, step.Select), refTo(t, p, step.Fill)
				if p, err = sess.Do(t.Context(), step); err != nil {
					t.Fatal(err)
				}
			}
			if !strings.Contains(p.At, "area_code=") || !strings.Contains(p.URL, "masked") {
				t.Fatalf("the address isn't the try's: %q (%q)", p.At, p.URL)
			}
			if got := slices.Contains(p.Wrote, "area_code=130000"); got != c.wrote || !c.wrote && len(p.Wrote) > 0 {
				t.Errorf("wrote %q, want %v", p.Wrote, c.wrote)
			}
		})
	}
}

// A value that stood elsewhere is found in each form that a text can have it
// in, whatever else the text holds.
func TestAValueIsFoundInEachFormOfIt(t *testing.T) {
	const pair = "area_code=a%2Fb+c%C3%A9"
	raw, plain := valueOf(pair)
	if plain != "a/b cé" {
		t.Fatal(plain)
	}
	for name, text := range map[string]string{
		"as written":                     `x="a%2Fb+c%C3%A9"`,
		"as read":                        `50% off: a/b cé`,
		"as another address writes it":   `50% off: /x?v=a%2fb%20c%c3%a9&w=1`,
		"with a plus for its space":      `50% off: a/b+cé`,
		"in JSON, its slash escaped":     `{"off":"50%","v":"a\/b cé"}`,
		"in JSON, its letters by number": `{"off":"50%","v":"a\u002fb c\u00e9"}`,
		"in a page, by its characters":   `<p>50% off</p><i data-v="a&#x2F;b c&eacute;">`,
		"in an address in a page's JSON": `<i data-v="{&quot;to&quot;:&quot;\/x?v=a%2Fb%20c%C3%A9&quot;}">`,
	} {
		if !has(text, raw, plain) {
			t.Errorf("%s: not found in %s", name, text)
		}
	}
	if has(`{"off":"50%","v":"a/b","w":"cé"}`, raw, plain) {
		t.Error("a text that hasn't got it is said to")
	}
}

// refTo is the ref of what a read calls label, "" for "".
func refTo(t *testing.T, p browser.Page, label string) string {
	t.Helper()
	if label == "" {
		return ""
	}
	for _, c := range p.Controls {
		if c.Label == label {
			return c.Ref
		}
	}
	for _, f := range p.Fields {
		if strings.HasPrefix(f.Label, label) {
			return f.Ref
		}
	}
	t.Fatalf("no %q on %+v", label, p)
	return ""
}
