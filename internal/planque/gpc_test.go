package planque

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// fakeGPC is tafs cloud's hosted-choice read: GET /v1/planque/gpc/{tenant}
// with the picture read's key, answering {"gpc": yes}, or what answer says.
type fakeGPC struct {
	srv    *httptest.Server
	yes    atomic.Bool
	reads  atomic.Int64
	mu     sync.Mutex
	answer func(w http.ResponseWriter, r *http.Request) bool
	paths  []string
	now    time.Time
}

func newFakeGPC(t *testing.T, yes bool) *fakeGPC {
	t.Helper()
	f := &fakeGPC{now: time.Now()}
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
		tenant, ok := strings.CutPrefix(r.URL.Path, "/v1/planque/gpc/")
		if r.Method != http.MethodGet || !ok || tenant == "" || strings.Contains(tenant, "/") {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+picturesTestKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"gpc": f.yes.Load()})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGPC) client() *GPC {
	return &GPC{URL: f.srv.URL + "/v1/planque/gpc", Key: func(context.Context) (string, error) { return picturesTestKey, nil },
		Client: f.srv.Client(), Now: func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }}
}

func (f *fakeGPC) answering(a func(w http.ResponseWriter, r *http.Request) bool) {
	f.mu.Lock()
	f.answer = a
	f.mu.Unlock()
}

// The hosted browser's Global Privacy Control is tafs cloud's answer for
// the account and nothing else: {"gpc": true} is yes, {"gpc": false} no,
// and every other answer, a failed read, a redirect, the picture read's
// answer, no URL or no key is no. An answer is used again for under a
// minute; a failure isn't kept.
func TestTheHostedGPCIsTafsCloudsAnswerAndEverythingElseIsNo(t *testing.T) {
	ctx := context.Background()
	f := newFakeGPC(t, true)
	g := f.client()
	if !g.Yes(ctx, "acct_1") {
		t.Fatal("tafs says yes")
	}
	f.mu.Lock()
	got := f.paths[len(f.paths)-1]
	f.mu.Unlock()
	if got != "/v1/planque/gpc/acct_1" {
		t.Fatalf("read at %q", got)
	}
	// Used again within the minute; a minute on, a choice turned off is no.
	n := f.reads.Load()
	f.yes.Store(false)
	if !g.Yes(ctx, "acct_1") || f.reads.Load() != n {
		t.Fatal("an answer under a minute old isn't used again")
	}
	f.mu.Lock()
	f.now = f.now.Add(gpcFresh)
	f.mu.Unlock()
	if g.Yes(ctx, "acct_1") || f.reads.Load() != n+1 {
		t.Fatal("a choice turned off, read after the minute, isn't no")
	}

	f.yes.Store(true)
	for name, a := range map[string]func(w http.ResponseWriter, r *http.Request) bool{
		"a 503":           func(w http.ResponseWriter, r *http.Request) bool { w.WriteHeader(503); return true },
		"a 401":           func(w http.ResponseWriter, r *http.Request) bool { w.WriteHeader(401); return true },
		"the picture yes": func(w http.ResponseWriter, r *http.Request) bool { w.Write([]byte(`{"pictures":true}`)); return true },
		"a string":        func(w http.ResponseWriter, r *http.Request) bool { w.Write([]byte(`{"gpc":"true"}`)); return true },
		"another field": func(w http.ResponseWriter, r *http.Request) bool {
			w.Write([]byte(`{"gpc":true,"also":1}`))
			return true
		},
		"gpc twice": func(w http.ResponseWriter, r *http.Request) bool {
			w.Write([]byte(`{"gpc":false,"gpc":true}`))
			return true
		},
		"another case": func(w http.ResponseWriter, r *http.Request) bool { w.Write([]byte(`{"GPC":true}`)); return true },
		"a redirect": func(w http.ResponseWriter, r *http.Request) bool {
			http.Redirect(w, r, "/v1/planque/gpc/other", http.StatusFound)
			return true
		},
	} {
		f.answering(a)
		fresh := f.client()
		if fresh.Yes(ctx, "acct_2") {
			t.Errorf("%s read as yes", name)
		}
		n := f.reads.Load()
		fresh.Yes(ctx, "acct_2")
		if f.reads.Load() != n+1 {
			t.Errorf("%s was kept: no second read", name)
		}
	}
	f.answering(nil)

	// Nothing configured, or plain HTTP, or no key: no.
	var none *GPC
	if none.Yes(ctx, "acct_1") {
		t.Error("a nil GPC says yes")
	}
	plain := f.client()
	plain.URL = strings.Replace(plain.URL, "https://", "http://", 1)
	if plain.Yes(ctx, "acct_1") {
		t.Error("a plain HTTP URL says yes")
	}
	noKey := f.client()
	noKey.Key = nil
	if noKey.Yes(ctx, "acct_1") {
		t.Error("no key says yes")
	}
}

// The answers are kept by account: one account's yes is never another's,
// read back to back within the minute (a cache keyed by anything but the
// tenant would give one the other's).
func TestTheHostedGPCIsKeptForEachAccountAlone(t *testing.T) {
	ctx := context.Background()
	f := newFakeGPC(t, false)
	f.answering(func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"gpc":` + map[bool]string{true: "true", false: "false"}[strings.HasSuffix(r.URL.Path, "/acct_yes")] + `}`))
		return true
	})
	g := f.client()
	for i := 0; i < 2; i++ {
		if !g.Yes(ctx, "acct_yes") {
			t.Fatalf("round %d: the account with the yes read no", i)
		}
		if g.Yes(ctx, "acct_no") {
			t.Fatalf("round %d: the account without the yes read the other's yes", i)
		}
	}
	if n := f.reads.Load(); n != 2 {
		t.Fatalf("%d reads: each account is read once and kept alone", n)
	}
}

// Every hosted start asks with the account's yes: a taf's call, its pay,
// the sign-in view (where a site sets its first cookies) and a hand-over.
func TestEveryHostedStartSendsGPCWithTheYes(t *testing.T) {
	for _, yes := range []bool{true, false} {
		e := newBrowserEnv(t)
		e.s.HostedHand = true
		e.s.GPC = newFakeGPC(t, yes).client()
		g := e.connect()
		last := func(what string) {
			t.Helper()
			if n := len(e.b.StartedGPC); n == 0 || e.b.StartedGPC[n-1] != yes {
				t.Fatalf("yes=%v, %s started with %v", yes, what, e.b.StartedGPC)
			}
		}
		e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
		last("a taf's call")
		if _, sc := e.call(g, "browse_checkout", map[string]any{"url": fakes.ShopCheckout}); sc["total"] == nil {
			t.Fatalf("checkout: %v", sc)
		}
		n := len(e.b.StartedGPC)
		e.call(g, "browse_pay", map[string]any{"url": fakes.ShopCheckout, "ref": "apply"})
		if len(e.b.StartedGPC) == n {
			t.Fatal("the pay started no session")
		}
		last("the pay")
		if st, out := e.startView(g.ID, map[string]any{"url": fakes.ShopLogin}); st != 200 {
			t.Fatalf("the sign-in view: %d %v", st, out)
		}
		last("the sign-in view")
		e2 := newBrowserEnv(t)
		e2.s.HostedHand = true
		e2.s.GPC = newFakeGPC(t, yes).client()
		g2 := e2.connect()
		if _, sc := e2.call(g2, browseHand, map[string]any{"url": fakes.ShopLogin, "words": "Sign in here, then tap Done"}); sc["hand"] == nil {
			t.Fatalf("the hand-over: %v", sc)
		}
		if n := len(e2.b.StartedGPC); n == 0 || e2.b.StartedGPC[n-1] != yes {
			t.Fatalf("yes=%v, a hand-over started with %v", yes, e2.b.StartedGPC)
		}
	}
}

// A hosted session sends Global Privacy Control only with the account's yes
// from tafs cloud, and only on a worker that takes it (GPCContract): an
// older worker refuses the field, so it isn't asked.
func TestAHostedSessionSendsGPCOnlyWithTheYesOnAWorkerThatTakesIt(t *testing.T) {
	open := func(yes bool, configure func(e *browserEnv)) []bool {
		e := newBrowserEnv(t)
		f := newFakeGPC(t, yes)
		e.s.GPC = f.client()
		if configure != nil {
			configure(e)
		}
		g := e.connect()
		e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
		return e.b.StartedGPC
	}
	if got := open(true, nil); len(got) == 0 || !got[0] {
		t.Fatalf("with the yes on today's worker: %v", got)
	}
	if got := open(false, nil); len(got) == 0 || got[0] {
		t.Fatalf("without the yes: %v", got)
	}
	if got := open(true, func(e *browserEnv) { e.s.GPC = nil }); len(got) == 0 || got[0] {
		t.Fatalf("with no read configured: %v", got)
	}
	if got := open(true, func(e *browserEnv) { e.b.Contract = browser.HoldContract; e.s.worker = workerCheck{} }); len(got) == 0 || got[0] {
		t.Fatalf("on a worker older than GPCContract: %v", got)
	}
}
