package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/words"
)

// picturesTestKey is the fake route's one key: never a real one.
const picturesTestKey = "pictures-test-key-0123456789abcdef"

// fakePictures is tafs cloud's picture read: GET /v1/planque/pictures/{tenant}
// with its one key, answering {"pictures": yes}, or what answer says.
type fakePictures struct {
	srv    *httptest.Server
	yes    atomic.Bool
	reads  atomic.Int64
	mu     sync.Mutex
	answer func(w http.ResponseWriter, r *http.Request) bool // true when it answered
	paths  []string
	now    time.Time
}

func newFakePictures(t *testing.T, yes bool) *fakePictures {
	t.Helper()
	f := &fakePictures{now: time.Now()}
	f.yes.Store(yes)
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.reads.Add(1)
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.EscapedPath())
		answer := f.answer
		f.mu.Unlock()
		if answer != nil && answer(w, r) {
			return
		}
		tenant, ok := strings.CutPrefix(r.URL.Path, "/v1/planque/pictures/")
		if r.Method != http.MethodGet || !ok || tenant == "" || strings.Contains(tenant, "/") {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+picturesTestKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"pictures": f.yes.Load()})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// client is planque's reader of f, on f's clock.
func (f *fakePictures) client() *Pictures {
	return &Pictures{URL: f.srv.URL + "/v1/planque/pictures", Key: func(context.Context) (string, error) { return picturesTestKey, nil },
		Client: f.srv.Client(), Now: func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }}
}

// later moves f's clock on.
func (f *fakePictures) later(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func (f *fakePictures) answering(a func(w http.ResponseWriter, r *http.Request) bool) {
	f.mu.Lock()
	f.answer = a
	f.mu.Unlock()
}

// The picture yes is tafs cloud's answer for the account and nothing else:
// {"pictures": true} is yes, {"pictures": false} no, and every other answer,
// a failed read, a redirect, no URL or no key is no. An answer is used again
// for under a minute; a failure isn't kept.
func TestThePictureYesIsTafsCloudsAnswerAndEverythingElseIsNo(t *testing.T) {
	ctx := context.Background()
	f := newFakePictures(t, true)
	p := f.client()
	if !p.Yes(ctx, "acct_1") {
		t.Fatal("tafs says yes")
	}
	f.mu.Lock()
	got := f.paths[len(f.paths)-1]
	f.mu.Unlock()
	if got != "/v1/planque/pictures/acct_1" {
		t.Fatalf("read at %q", got)
	}
	// The tenant is one path segment, escaped: never a way to another route.
	p.Yes(ctx, "../grants?x=1")
	f.mu.Lock()
	got = f.paths[len(f.paths)-1]
	f.mu.Unlock()
	if got != "/v1/planque/pictures/..%2Fgrants%3Fx=1" {
		t.Errorf("a tenant with a slash read at %q", got)
	}

	// Used again within the minute: no second read.
	n := f.reads.Load()
	f.yes.Store(false)
	if !p.Yes(ctx, "acct_1") || f.reads.Load() != n {
		t.Fatal("an answer under a minute old isn't used again")
	}
	// A minute on, it's read again, and a withdrawn yes is no.
	f.later(picturesFresh)
	if p.Yes(ctx, "acct_1") || f.reads.Load() != n+1 {
		t.Fatal("a withdrawn yes, read after the minute, isn't no")
	}

	// Every other answer is no, and isn't kept: the next ask reads again.
	f.yes.Store(true)
	for name, a := range map[string]func(w http.ResponseWriter, r *http.Request) bool{
		"a 503": func(w http.ResponseWriter, r *http.Request) bool { w.WriteHeader(503); return true },
		"a 401": func(w http.ResponseWriter, r *http.Request) bool { w.WriteHeader(401); return true },
		"a 500 that says yes": func(w http.ResponseWriter, r *http.Request) bool {
			w.WriteHeader(500)
			w.Write([]byte(`{"pictures":true}`))
			return true
		},
		"a redirect": func(w http.ResponseWriter, r *http.Request) bool {
			http.Redirect(w, r, "/v1/planque/pictures/other", http.StatusFound)
			return true
		},
		"a string": func(w http.ResponseWriter, r *http.Request) bool { w.Write([]byte(`{"pictures":"true"}`)); return true },
		"another field": func(w http.ResponseWriter, r *http.Request) bool {
			w.Write([]byte(`{"pictures":true,"also":1}`))
			return true
		},
		"pictures twice": func(w http.ResponseWriter, r *http.Request) bool {
			w.Write([]byte(`{"pictures":false,"pictures":true}`))
			return true
		},
		// A decoder that fills a struct matches keys in any case and keeps
		// the last: each of these would read as yes there.
		"pictures, then PICTURES": func(w http.ResponseWriter, r *http.Request) bool {
			w.Write([]byte(`{"pictures":false,"PICTURES":true}`))
			return true
		},
		"pictures, then an escaped pictures": func(w http.ResponseWriter, r *http.Request) bool {
			w.Write([]byte(`{"pictures":false,"pict\u0075res":true}`))
			return true
		},
		"Pictures":    func(w http.ResponseWriter, r *http.Request) bool { w.Write([]byte(`{"Pictures":true}`)); return true },
		"no pictures": func(w http.ResponseWriter, r *http.Request) bool { w.Write([]byte(`{}`)); return true },
		"null":        func(w http.ResponseWriter, r *http.Request) bool { w.Write([]byte(`{"pictures":null}`)); return true },
		"two answers": func(w http.ResponseWriter, r *http.Request) bool {
			w.Write([]byte(`{"pictures":true}{"pictures":true}`))
			return true
		},
		"too long": func(w http.ResponseWriter, r *http.Request) bool {
			w.Write([]byte(`{"pictures":true}` + strings.Repeat(" ", 2000)))
			return true
		},
		"too slow": func(w http.ResponseWriter, r *http.Request) bool { time.Sleep(300 * time.Millisecond); return false },
	} {
		f.answering(a)
		q := f.client()
		hc := *q.Client
		hc.Timeout = 100 * time.Millisecond
		q.Client = &hc
		before := f.reads.Load()
		if q.Yes(ctx, "acct_2") || q.Yes(ctx, "acct_2") {
			t.Errorf("%s: yes", name)
		}
		if f.reads.Load() != before+2 {
			t.Errorf("%s: a failure was kept (%d reads)", name, f.reads.Load()-before)
		}
	}
	f.answering(nil)

	// No reader, no URL, a URL that isn't HTTPS, no key, a key that can't
	// be read or the wrong key: no, and nothing is sent without a key.
	before := f.reads.Load()
	var none *Pictures
	for name, q := range map[string]*Pictures{
		"nil":           none,
		"no URL":        {Key: f.client().Key, Client: f.srv.Client()},
		"plain http":    {URL: strings.Replace(f.srv.URL, "https://", "http://", 1) + "/v1/planque/pictures", Key: f.client().Key, Client: f.srv.Client()},
		"a query":       {URL: f.srv.URL + "/v1/planque/pictures?x=1", Key: f.client().Key, Client: f.srv.Client()},
		"no key":        {URL: f.srv.URL + "/v1/planque/pictures", Client: f.srv.Client()},
		"an empty key":  {URL: f.srv.URL + "/v1/planque/pictures", Key: func(context.Context) (string, error) { return "", nil }, Client: f.srv.Client()},
		"a failed read": {URL: f.srv.URL + "/v1/planque/pictures", Key: func(context.Context) (string, error) { return "", context.DeadlineExceeded }, Client: f.srv.Client()},
	} {
		if q.Yes(ctx, "acct_3") {
			t.Errorf("%s: yes", name)
		}
	}
	if f.reads.Load() != before {
		t.Errorf("%d reads went out without a usable URL and key", f.reads.Load()-before)
	}
	wrong := f.client()
	wrong.Key = func(context.Context) (string, error) { return "another-key-0123456789abcdef0123", nil }
	if wrong.Yes(ctx, "acct_3") {
		t.Error("the wrong key: yes")
	}
	if (&Pictures{URL: f.srv.URL + "/v1/planque/pictures", Key: f.client().Key, Client: f.srv.Client()}).Yes(ctx, "") {
		t.Error("no tenant: yes")
	}
}

// The answer is read token by token: exactly {"pictures": true|false},
// one key spelled so once decoded, and nothing before or after it but
// whitespace.
func TestThePictureAnswerReadsOneWayOnly(t *testing.T) {
	for raw, want := range map[string][2]bool{
		`{"pictures":true}`:                       {true, true},
		`{"pictures":false}`:                      {false, true},
		" {\"pictures\" : true}\n":                {true, true},
		`{"pict\u0075res":true}`:                  {true, true},
		`{"pictures":false,"PICTURES":true}`:      {},
		`{"pictures":false,"pict\u0075res":true}`: {},
		`{"pictures":true,"pictures":false}`:      {},
		`{"pictures":false,"pictures":true}`:      {},
		`{"Pictures":true}`:                       {},
		`{"PICTURES":true}`:                       {},
		`{}`:                                      {},
		`{"pictures":null}`:                       {},
		`{"pictures":1}`:                          {},
		`{"pictures":"true"}`:                     {},
		`{"pictures":[true]}`:                     {},
		`{"pictures":{"yes":true}}`:               {},
		`{"pictures":true,"also":1}`:              {},
		`{"also":1,"pictures":true}`:              {},
		`{"pictures":true}{"pictures":true}`:      {},
		`{"pictures":true} true`:                  {},
		`{"pictures":true,}`:                      {},
		`{"pictures":true`:                        {},
		`[{"pictures":true}]`:                     {},
		`true`:                                    {},
		``:                                        {},
	} {
		if yes, ok := pictureAnswer([]byte(raw)); [2]bool{yes, ok} != want {
			t.Errorf("%q: yes %v ok %v, want %v", raw, yes, ok, want)
		}
	}
}

// The picture yes is read for the grant's own account at each place the AI
// could see a picture: a Chrome grant without it (a refused read too) is
// worded with the kept record and that the AI sees none, never the look, and
// browse_look is refused before any browser opens. The kept record follows
// only the pairer's choice (d-2026-12-14-pm-record-optin): a yes withdrawn,
// or never given, keeps a Chrome step's picture as before.
func TestAWithdrawnOrUnreadPictureYesStopsTheLookButNotTheKeptRecord(t *testing.T) {
	ctx := context.Background()
	c := newChromeRig(t)
	c.r.connect(t, "c1")
	c.s.ChromeScreenshots = true
	// Words the phone signs (digest_v 2): a kept picture needs ChromeKept
	// in them (signedKept).
	c.s.DigestV2 = true
	en := words.Approve("en")

	// An ask can't set shots, even with the yes: only planque does, from
	// tafs's answer.
	st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": KindBrowser, "agent": "agt_taf", "agent_name": "Shop runs",
		"tools": []any{map[string]any{"tool": browseOpen}}, "browser": map[string]any{"driver": DriverExtension, "chrome": c.r.chrome, "sites": []string{"shop.example"}, "shots": true}}, nil, "k_setup")
	if st != http.StatusBadRequest || !strings.Contains(fmt.Sprint(out), "browser.shots") {
		t.Fatalf("an ask carrying shots: %d %v", st, out)
	}
	// Nor the record mark.
	st, out = c.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": KindBrowser, "agent": "agt_taf", "agent_name": "Shop runs",
		"tools": []any{map[string]any{"tool": browseOpen}}, "browser": map[string]any{"driver": DriverExtension, "chrome": c.r.chrome, "sites": []string{"shop.example"}, "record": true}}, nil, "k_setup")
	if st != http.StatusBadRequest || !strings.Contains(fmt.Sprint(out), "browser.record") {
		t.Fatalf("an ask carrying record: %d %v", st, out)
	}
	send := func(g *Grant, id, site string) bool {
		t.Helper()
		if err := c.s.sendChromeStep(ctx, tenant, chromeStep{Shots: signedKept(g), ID: id, ChromeID: c.r.chrome, Run: "run_" + id, Grant: g.ID, Sites: []string{site}, Op: "act"}); err != nil {
			t.Fatal(err)
		}
		_, err := getDoc(ctx, c.s.KV, pkChromeShotAllowed(c.r.chrome, id), "-", &chromeShotAllowed{})
		return err == nil
	}

	// A refused read (tafs answers 401) words the grant with the kept record
	// and that the AI sees none: no look, and no "no screenshots", which a
	// kept picture would make untrue.
	c.pics.answering(func(w http.ResponseWriter, r *http.Request) bool { w.WriteHeader(http.StatusUnauthorized); return true })
	g := c.grantOn(t, "agt_taf", []string{"shop.example"}, browseOpen, browseAct)
	b := g.Request.Browser
	if b.Shots || !b.Record || !strings.Contains(g.Text, chromeKeptWords(en)) || strings.Contains(g.Text, en.ChromeLook) || strings.Contains(g.Text, en.ChromeNoShots) || signedShots(g) || !signedKept(g) {
		t.Fatalf("a refused read: shots %v, record %v, text %q", b.Shots, b.Record, g.Text)
	}
	// Its act is pictured all the same: the pairer chose to keep them.
	if !send(g, "stp_r", "shop.example") {
		t.Fatal("a step on a grant worded without the yes isn't pictured")
	}
	// So does a no.
	c.pics.answering(nil)
	c.pics.yes.Store(false)
	c.pics.later(picturesFresh)
	g = c.grantOn(t, "agt_taf", []string{"shop2.example"}, browseOpen, browseAct)
	if b := g.Request.Browser; b.Shots || !b.Record || !strings.Contains(g.Text, chromeKeptWords(en)) || strings.Contains(g.Text, en.ChromeLook) {
		t.Fatalf("no yes: shots %v, record %v, text %q", b.Shots, b.Record, g.Text)
	}

	// With the yes, the grant says it and a step that acts is pictured.
	c.pics.yes.Store(true)
	c.pics.later(picturesFresh)
	g = c.grantOn(t, "agt_taf", []string{"shop3.example"}, browseOpen, browseAct)
	if b := g.Request.Browser; !b.Shots || !b.Record || !strings.Contains(g.Text, chromeShotsWords(en)) {
		t.Fatalf("the yes: shots %v, record %v, text %q", b.Shots, b.Record, g.Text)
	}
	if !send(g, "stp_1", "shop3.example") {
		t.Fatal("a step under the yes isn't pictured")
	}
	// Withdrawn: the AI's look stops (below), but the kept record is the
	// pairer's alone, so the next steps are still pictured.
	c.pics.yes.Store(false)
	c.pics.later(picturesFresh)
	if !send(g, "stp_2", "shop3.example") || !send(g, "stp_3", "shop3.example") {
		t.Fatal("a step after the yes was withdrawn isn't pictured, though its pairer keeps pictures")
	}
	c.pics.yes.Store(true)
	c.pics.later(picturesFresh)

	// browse_look in the hosted browser: withdrawn, refused before any
	// browser opens; given again, taken.
	e := newBrowserEnv(t)
	e.s.Look = true
	lg := e.connectLook()
	e.b.Picture = []byte("\xff\xd8\xff a covered picture")
	e.pics.yes.Store(false)
	e.pics.later(picturesFresh)
	before := e.b.Sessions
	if _, out := e.call(lg, browseLook, map[string]any{"url": "https://shop.example/"}); out["code"] != CodeLookNotConsented {
		t.Fatalf("a withdrawn yes: %v", out)
	}
	if e.b.Sessions != before || len(e.b.PicturesAsked) != 0 {
		t.Fatalf("a browser opened: %d sessions, pictures %v", e.b.Sessions-before, e.b.PicturesAsked)
	}
	e.pics.answering(func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	})
	e.pics.yes.Store(true)
	e.pics.later(picturesFresh)
	if _, out := e.call(lg, browseLook, map[string]any{"url": "https://shop.example/"}); out["code"] != CodeLookNotConsented {
		t.Fatalf("tafs unreachable: %v", out)
	}
	e.pics.answering(nil)
	if _, out := e.call(lg, browseLook, map[string]any{"url": "https://shop.example/"}); out["code"] == CodeLookNotConsented {
		t.Fatalf("the yes again: %v", out)
	}
}
