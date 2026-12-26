package browserworker

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/webbotauth"
)

func agentWorker(t *testing.T) (*Local, ed25519.PrivateKey) {
	t.Helper()
	w := worker(t)
	seed := make([]byte, ed25519.SeedSize)
	seed[0] = 7
	k := ed25519.NewKeyFromSeed(seed)
	signer, err := webbotauth.New("https://agent.example", k)
	if err != nil {
		t.Fatal(err)
	}
	w.Agent = &Agent{Signer: signer, Token: "KIFF-agent/1", MinGap: time.Millisecond}
	return w, k
}

func agentShop(t *testing.T, robots string) *fakes.Shop {
	t.Helper()
	s := fakes.NewShop()
	s.Robots = robots
	t.Cleanup(s.Close)
	return s
}

// verifies says a request's headers carry a web-bot-auth signature by key
// over its authority and Signature-Agent.
func verifies(t *testing.T, h http.Header, authority string, key ed25519.PrivateKey) bool {
	t.Helper()
	input := strings.TrimPrefix(h.Get("Signature-Input"), "sig1=")
	m := regexp.MustCompile(`^sig1=:([A-Za-z0-9+/=]+):$`).FindStringSubmatch(h.Get("Signature"))
	if input == "" || m == nil || !strings.Contains(input, `tag="web-bot-auth"`) {
		return false
	}
	raw, _ := base64.StdEncoding.DecodeString(m[1])
	base := `"@authority": ` + authority + "\n" + `"signature-agent": ` + h.Get("Signature-Agent") + "\n" + `"@signature-params": ` + input
	return ed25519.Verify(key.Public().(ed25519.PublicKey), []byte(base), raw)
}

// The agent signs every request it lets through, the page's and robots.txt
// alike, says who it is in the User-Agent after Chromium's own, keeps the
// browser's client hints, and a sign-in still holds; a page robots.txt
// disallows is never sent, so nothing refused carries a signature.
func TestTheAgentSignsWhatItLetsThroughAndObeysRobots(t *testing.T) {
	w, k := agentWorker(t)
	s := agentShop(t, "User-agent: *\nDisallow: /checkout\n")
	authority := strings.TrimPrefix(s.URL, "http://")
	ctx := context.Background()
	sess, err := w.Start(ctx, posting(startFor(s.Server), s.URL, "/login"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	p, err := sess.Open(ctx, s.URL+"/login")
	if err != nil {
		t.Fatal(err)
	}
	seen := s.Seen("/login")
	if len(seen) == 0 {
		t.Fatal("the page wasn't requested")
	}
	h := seen[len(seen)-1]
	if !verifies(t, h, authority, k) || h.Get("Signature-Agent") != `"https://agent.example"` {
		t.Fatalf("the page's request isn't signed: %v", h)
	}
	if ua := h.Get("User-Agent"); !strings.HasSuffix(ua, " KIFF-agent/1 (+https://agent.example)") || !strings.Contains(ua, "Chrome/") {
		t.Errorf("User-Agent %q", ua)
	}
	if h.Get("Sec-Ch-Ua") == "" {
		t.Errorf("the browser's client hints were dropped: %v", h)
	}
	r := s.Seen("/robots.txt")
	if len(r) != 1 || !verifies(t, r[0], authority, k) || !strings.Contains(r[0].Get("User-Agent"), "KIFF-agent/1") {
		t.Fatalf("robots.txt: %v", r)
	}
	// A sign-in made through signed requests still holds: the cookie goes on
	// with the headers the worker set.
	if _, err := sess.Do(ctx, stepFill(find(p.Fields, "Email").Ref, "ana@example.com")); err != nil {
		t.Fatal(err)
	}
	if p, err = sess.Do(ctx, stepClick(find(p.Controls, "Sign in").Ref)); err != nil || !strings.Contains(p.Text, "Signed in as ana") {
		t.Fatalf("sign in: %v %+v", err, p)
	}
	if p, err = sess.Open(ctx, s.URL+"/item/pen"); err != nil || !strings.Contains(p.Text, "Signed in as ana") {
		t.Fatalf("the sign-in after it: %v %+v", err, p)
	}
	// robots.txt disallows the checkout: refused before it's sent.
	if _, err := sess.Open(ctx, s.URL+"/checkout"); err == nil || !strings.Contains(err.Error(), "robots.txt") {
		t.Fatalf("a disallowed page: %v", err)
	}
	if got := s.Seen("/checkout"); len(got) != 0 {
		t.Fatalf("a disallowed page was sent: %v", got)
	}
	if r := s.Seen("/robots.txt"); len(r) != 1 {
		t.Errorf("robots.txt read %d times in one session", len(r))
	}
}

// robots.txt per RFC 9309: none (a 404) allows every page; one that can't be
// read (a 503) refuses every page of the host for the session.
func TestRobotsThatCantBeReadRefusesAndNoneAllows(t *testing.T) {
	w, _ := agentWorker(t)
	ctx := context.Background()
	none := agentShop(t, "")
	sess, err := w.Start(ctx, startFor(none.Server))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Open(ctx, none.URL+"/item/pen"); err != nil {
		t.Errorf("no robots.txt: %v", err)
	}
	sess.Close(ctx)
	down := agentShop(t, "")
	down.RobotsStatus = http.StatusServiceUnavailable
	sess, err = w.Start(ctx, startFor(down.Server))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	if _, err := sess.Open(ctx, down.URL+"/item/pen"); err == nil || !strings.Contains(err.Error(), "robots.txt") {
		t.Errorf("robots.txt answering 503: %v", err)
	}
	if got := down.Seen("/item/pen"); len(got) != 0 {
		t.Errorf("a page was sent while robots.txt couldn't be read: %d", len(got))
	}
}

// The agent's crawl-delay spaces the pages it opens on one host.
func TestTheCrawlDelaySpacesPages(t *testing.T) {
	w, _ := agentWorker(t)
	s := agentShop(t, "User-agent: KIFF-agent\nCrawl-delay: 1.5\n")
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s.Server))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	// The spacing runs from the first page's request, which comes after this.
	began := time.Now()
	if _, err := sess.Open(ctx, s.URL+"/item/pen"); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Open(ctx, s.URL+"/cart"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < 1500*time.Millisecond {
		t.Errorf("two pages in %v, inside the 1.5 s crawl-delay", took)
	}
}

// The worker says who it is and disguises nothing: none of its code or the
// scripts it puts in pages overrides a value the browser reports about
// itself (its User-Agent over CDP, which drops the client hints, the
// navigator, WebGL, canvas, the screen, the time zone or the locale).
func TestTheWorkerOverridesNoBrowserValue(t *testing.T) {
	forbidden := []string{
		"setUserAgentOverride", "setDeviceMetricsOverride", "setTimezoneOverride", "setLocaleOverride", "setGeolocationOverride",
		"setHardwareConcurrencyOverride", "setNavigatorOverrides", "defineProperty(Navigator",
		"navigator.webdriver", "Navigator.prototype", "WebGLRenderingContext", "HTMLCanvasElement.prototype",
		"CanvasRenderingContext2D.prototype", "getParameter", "userAgentData", "hardwareConcurrency", "deviceMemory",
		"Screen.prototype", "screen.width", "Intl.DateTimeFormat.prototype",
	}
	files, _ := filepath.Glob("*.go")
	js, _ := filepath.Glob("*.js")
	for _, f := range append(files, js...) {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range forbidden {
			if strings.Contains(string(b), w) {
				t.Errorf("%s overrides a browser value: %q", f, w)
			}
		}
		// The egress guards take features away that would go around the
		// proxy: the camera and microphone removed (undefined), and a service
		// worker's registration refused. Those forms alone touch navigator.
		rest := string(b)
		for _, allowed := range []string{
			`Object.defineProperty(navigator, 'mediaDevices', {value: undefined,`,
			`Object.defineProperty(navigator.serviceWorker, "register", {value: () => Promise.reject(`,
			`Object.defineProperty(navigator.serviceWorker, "register", no)`,
			// Global Privacy Control (gpcScript): a property Chromium doesn't have,
			// set true only in a session whose account said yes. It's the
			// person's choice, the page half of the Sec-GPC header, and says
			// nothing about the browser.
			`Object.defineProperty(navigator, 'globalPrivacyControl', {value: true, writable: false, configurable: false, enumerable: true})`,
		} {
			rest = strings.ReplaceAll(rest, allowed, "")
		}
		if strings.Contains(rest, "defineProperty(navigator") {
			t.Errorf("%s overrides a navigator member", f)
		}
	}
	if len(files) < 5 {
		t.Fatalf("read %d files: the scan isn't reading the worker", len(files))
	}
}

// The directory's origin is an https origin the signer checks; the agent's
// User-Agent keeps Chromium's own string whole.
func TestTheAgentsUserAgentKeepsTheBrowsersOwn(t *testing.T) {
	signer, _ := webbotauth.New("https://agent.example", ed25519.NewKeyFromSeed(make([]byte, 32)))
	a := &Agent{Signer: signer, Token: "KIFF-agent/1"}
	own := "Mozilla/5.0 (X11; Linux aarch64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/131.0.0.0 Safari/537.36"
	if got := a.userAgent(own); got != own+" KIFF-agent/1 (+https://agent.example)" {
		t.Fatalf("%q", got)
	}
	if a.name() != "KIFF-agent" {
		t.Fatalf("name %q", a.name())
	}
	if _, err := url.Parse(signer.Agent); err != nil {
		t.Fatal(err)
	}
}

// A robots.txt that redirects to another host: that host gets a signature
// made for its own authority, never the first host's.
func TestARobotsRedirectToAnotherHostIsSignedForThatHost(t *testing.T) {
	w, k := agentWorker(t)
	other := agentShop(t, "User-agent: *\nAllow: /\n")
	s := agentShop(t, "")
	s.RobotsRedirect = other.URL + "/robots.txt"
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s.Server))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	if _, err := sess.Open(ctx, s.URL+"/item/pen"); err != nil {
		t.Fatalf("open: %v", err)
	}
	got := other.Seen("/robots.txt")
	if len(got) != 1 {
		t.Fatalf("the redirect's host was asked %d times", len(got))
	}
	if !verifies(t, got[0], strings.TrimPrefix(other.URL, "http://"), k) {
		t.Fatalf("the other host's request isn't signed for its own authority: %v", got[0])
	}
	if verifies(t, got[0], strings.TrimPrefix(s.URL, "http://"), k) {
		t.Fatal("the other host got the first host's signature")
	}
}

// A page whose host's spacing doesn't come round within the call's time is
// said as busy, never as a robots.txt refusal.
func TestASpacingThatOutlastsTheCallIsBusyNotARobotsRefusal(t *testing.T) {
	signer, _ := webbotauth.New("https://agent.example", ed25519.NewKeyFromSeed(make([]byte, 32)))
	s := &session{agent: &Agent{Signer: signer, Token: "KIFF-agent/1"}}
	u, _ := url.Parse("https://shop.example/a")
	h := &hostRobots{sem: make(chan struct{}, 1), rules: robotsRules{delay: 5 * time.Second}, last: time.Now(), read: time.Now()}
	s.robots = map[string]*hostRobots{"shop.example": h}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if got := s.robotsAllow(ctx, u, 0); got != robotsBusy {
		t.Fatalf("a spacing past the call's time: %v, want busy", got)
	}
	h.rules.disallow = []string{"/a"}
	if got := s.robotsAllow(context.Background(), u, 0); got != robotsRefuse {
		t.Fatalf("a disallowed page: %v, want refuse", got)
	}
}

// A crawl-delay up to the agent's longest (60 s) is kept: a pause the call
// can't wait out is answered at once with its seconds, for the taf to wait
// and open the page again. A site asking for more is treated as not open to
// the agent, never visited faster than it asks.
func TestACrawlDelayUpToAMinuteIsAPauseAndLongerClosesTheSite(t *testing.T) {
	signer, _ := webbotauth.New("https://agent.example", ed25519.NewKeyFromSeed(make([]byte, 32)))
	s := &session{agent: &Agent{Signer: signer, Token: "KIFF-agent/1"}}
	u, _ := url.Parse("https://shop.example/a")
	h := &hostRobots{sem: make(chan struct{}, 1), rules: robotsRules{delay: 45 * time.Second}, last: time.Now(), read: time.Now()}
	s.robots = map[string]*hostRobots{"shop.example": h}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if got := s.robotsAllow(ctx, u, 0); got != robotsBusy {
		t.Fatalf("a 45 s crawl-delay: %v, want busy", got)
	}
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("a pause the call can't wait out was waited for %s", waited)
	}
	if secs := s.paceWait.Load(); secs < 44 || secs > 45 {
		t.Fatalf("the pause left: %d s, want about 45", secs)
	}
	h.rules.delay = 61 * time.Second
	if got := s.robotsAllow(ctx, u, 0); got != robotsClosed {
		t.Fatalf("a 61 s crawl-delay: %v, want closed", got)
	}
	h.rules.delay, h.last = 60*time.Second, time.Time{}
	if got := s.robotsAllow(ctx, u, 0); got != robotsGo {
		t.Fatalf("a 60 s crawl-delay's first page: %v, want go", got)
	}
}

// Through the hosted browser's own request handler: a site's pause the call
// can't wait out comes back at once as a PacedError with its seconds, not
// as the call running out of time (the handler measures the pause against
// the running call's deadline).
func TestAPauseTheCallCantWaitOutComesBackAtOnce(t *testing.T) {
	w, _ := agentWorker(t)
	w.NavigateWait = 3 * time.Second
	s := agentShop(t, "User-agent: KIFF-agent\nCrawl-delay: 5\n")
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s.Server))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	if _, err := sess.Open(ctx, s.URL+"/item/pen"); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_, err = sess.Open(ctx, s.URL+"/cart")
	var paced *browser.PacedError
	if !errors.As(err, &paced) || paced.RetryAfter < 3 || paced.RetryAfter > 5 {
		t.Fatalf("a pause past the call's time: %v, want a PacedError of about 5 s", err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("the pause was waited for %s before it was answered", took)
	}
}

// planque starts a session per call, so the spacing and robots.txt are the
// worker's, kept across sessions: a second session on a site with
// Crawl-delay 5, right after a first, gets the pause's seconds back
// (RetryAfter about 5) instead of opening; the 1 s floor holds across
// sessions too; and robots.txt is read once for both.
func TestTheSpacingHoldsAcrossSessions(t *testing.T) {
	w, _ := agentWorker(t)
	w.NavigateWait = 3 * time.Second
	ctx := context.Background()
	open := func(s *fakes.Shop, path string) error {
		sess, err := w.Start(ctx, startFor(s.Server))
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close(ctx)
		_, err = sess.Open(ctx, s.URL+path)
		return err
	}
	slow := agentShop(t, "User-agent: KIFF-agent\nCrawl-delay: 5\n")
	if err := open(slow, "/item/pen"); err != nil {
		t.Fatal(err)
	}
	var paced *browser.PacedError
	if err := open(slow, "/cart"); !errors.As(err, &paced) || paced.RetryAfter < 3 || paced.RetryAfter > 5 {
		t.Fatalf("a second session inside the crawl-delay: %v, want a pause of about 5 s", err)
	}
	if n := len(slow.Seen("/robots.txt")); n != 1 {
		t.Fatalf("robots.txt read %d times across sessions", n)
	}
	// No crawl-delay: the agent's floor (1 s, as the worker runs) between
	// two sessions' pages.
	w.Agent.MinGap = time.Second
	plain := agentShop(t, "User-agent: *\nAllow: /\n")
	if err := open(plain, "/item/pen"); err != nil {
		t.Fatal(err)
	}
	if err := open(plain, "/cart"); err != nil {
		t.Fatal(err)
	}
	at := func(path string) time.Time {
		seen := plain.Seen(path)
		if len(seen) != 1 {
			t.Fatalf("%s asked %d times", path, len(seen))
		}
		ts, err := time.Parse(time.RFC3339Nano, seen[0].Get(fakes.SeenAt))
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	if gap := at("/cart").Sub(at("/item/pen")); gap < 950*time.Millisecond {
		t.Fatalf("two sessions' pages reached the site %v apart, inside the 1 s floor", gap)
	}
}

// A click onto a page the site's spacing holds back says so as an open
// does: a PacedError with its seconds, not the error page.
func TestAClickOntoAPausedPageIsAPacedError(t *testing.T) {
	w, _ := agentWorker(t)
	w.NavigateWait = 3 * time.Second
	s := agentShop(t, "User-agent: KIFF-agent\nCrawl-delay: 5\n")
	ctx := context.Background()
	sess, err := w.Start(ctx, startFor(s.Server))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	page, err := sess.Open(ctx, s.URL+"/item/pen")
	if err != nil {
		t.Fatal(err)
	}
	_, err = sess.Do(ctx, browser.Step{Click: mustLink(t, page, "Cart")})
	var paced *browser.PacedError
	if !errors.As(err, &paced) || paced.RetryAfter < 3 || paced.RetryAfter > 5 {
		t.Fatalf("a click onto a paused page: %v, want a PacedError of about 5 s", err)
	}
}

// A call that ends while a slow robots.txt is being read doesn't close the
// site to the calls after it: robots.txt is read on its own time, so the
// next session, with time to spare, finds it read and opens its page.
func TestACallEndingMidReadLeavesRobotsReadForTheNext(t *testing.T) {
	w, _ := agentWorker(t)
	s := agentShop(t, "User-agent: *\nAllow: /\n")
	s.RobotsDelay = 8 * time.Second
	w.RobotsWait = 20 * time.Second // the read outlasts the call, never its own bound
	ctx := context.Background()
	start := func() browser.Session {
		sess, err := w.Start(ctx, startFor(s.Server))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = sess.Close(ctx) })
		return sess
	}
	// The first call's deadline falls mid-read: robots.txt is asked for
	// within its first seconds and answers 8 s after that. The window is wide on both sides, so a slow
	// machine still ends the call while the read is running.
	first := start() // its browser is up before the call's clock runs
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	began := time.Now()
	_, _ = first.Open(short, s.URL+"/item/pen")
	seen := s.Seen("/robots.txt")
	if len(seen) != 1 {
		t.Fatalf("robots.txt asked for %d times in the first call", len(seen))
	}
	at, err := time.Parse(time.RFC3339Nano, seen[0].Get(fakes.SeenAt))
	if err != nil || at.Sub(began) > 4*time.Second {
		t.Skipf("robots.txt was asked for too late (%v) to end the call mid-read", at.Sub(began))
	}
	// The read finishes on its own time: its delay from when it was asked.
	time.Sleep(time.Until(at.Add(s.RobotsDelay + time.Second)))
	if _, err := start().Open(ctx, s.URL+"/cart"); err != nil {
		t.Fatalf("the next session after a call ended mid-read: %v", err)
	}
	if n := len(s.Seen("/robots.txt")); n != 1 {
		t.Fatalf("robots.txt read %d times", n)
	}
}

// lastSlot is the latest slot a call has taken on any site w keeps.
func lastSlot(w *Local) time.Time {
	w.paceMu.Lock()
	hosts := make([]*hostRobots, 0, len(w.pace))
	for _, h := range w.pace {
		hosts = append(hosts, h)
	}
	w.paceMu.Unlock()
	var last time.Time
	for _, h := range hosts {
		h.sem <- struct{}{}
		if h.last.After(last) {
			last = h.last
		}
		<-h.sem
	}
	return last
}

// A call waiting behind another on the same site keeps its own deadline:
// the first takes its slot and waits outside the host's lock, so a second
// whose slot lies past its deadline is answered busy at once with its
// seconds, not after the first's wait.
func TestACallBehindAnotherKeepsItsOwnDeadline(t *testing.T) {
	w, _ := agentWorker(t)
	s := agentShop(t, "User-agent: KIFF-agent\nCrawl-delay: 3\n")
	ctx := context.Background()
	start := func() browser.Session {
		sess, err := w.Start(ctx, startFor(s.Server))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = sess.Close(ctx) })
		return sess
	}
	if _, err := start().Open(ctx, s.URL+"/item/pen"); err != nil {
		t.Fatal(err)
	}
	// Both browsers are up, and the first call has its slot, before the second's clock runs: what's timed is the wait for a
	// slot, never a browser's start.
	ahead, behind := start(), start()
	opened := lastSlot(w)
	waiting := make(chan error, 1)
	go func() { _, err := ahead.Open(ctx, s.URL+"/cart"); waiting <- err }() // takes the next slot, about 3 s on
	for !lastSlot(w).After(opened) {
		select {
		case err := <-waiting:
			t.Fatalf("the call ahead ended before it took its slot: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	began := time.Now()
	_, err := behind.Open(short, s.URL+"/login")
	var paced *browser.PacedError
	if !errors.As(err, &paced) || paced.RetryAfter < 4 {
		t.Fatalf("a call behind another, past its deadline: %v, want a PacedError of about 5 s", err)
	}
	if took := time.Since(began); took > 1500*time.Millisecond {
		t.Fatalf("it answered after %s, held behind the other call", took)
	}
	if err := <-waiting; err != nil {
		t.Fatalf("the waiting call: %v", err)
	}
}

// The worker's map keeps only the sites visited lately: an entry idle past
// robotsKept goes at the next sweep, one in use or visited lately stays.
func TestTheWorkerForgetsSitesIdleForAnHour(t *testing.T) {
	l := &Local{}
	old := time.Now().Add(-2 * robotsKept)
	l.pace = map[string]*hostRobots{
		"idle.example":   {sem: make(chan struct{}, 1), read: old, last: old},
		"recent.example": {sem: make(chan struct{}, 1), read: old, last: time.Now()},
		"busy.example":   {sem: make(chan struct{}, 1), read: old, last: old},
	}
	l.pace["busy.example"].sem <- struct{}{} // in use
	idle := l.pace["idle.example"]
	s := &session{owner: l}
	_ = s.hostFor("new.example")
	if _, ok := l.pace["idle.example"]; ok || !idle.gone {
		t.Errorf("an idle site was kept, or not marked dropped (gone %v)", idle.gone)
	}
	if l.pace["recent.example"].gone || l.pace["busy.example"].gone {
		t.Error("a kept site was marked dropped")
	}
	for _, h := range []string{"recent.example", "busy.example", "new.example"} {
		if _, ok := l.pace[h]; !ok {
			t.Errorf("%s was dropped", h)
		}
	}
	// Swept at most every robotsKept: a second call doesn't sweep again.
	l.pace["idle2.example"] = &hostRobots{sem: make(chan struct{}, 1), read: old, last: old}
	_ = s.hostFor("new.example")
	if _, ok := l.pace["idle2.example"]; !ok {
		t.Error("swept again within robotsKept")
	}
}

// A call that found a host's entry just before the sweep dropped it goes
// back to the map once it holds the lock, so its page and the next one on
// that host are spaced on one entry, not two.
func TestACallBehindTheSweepTakesTheHostsCurrentEntry(t *testing.T) {
	l := &Local{}
	old := time.Now().Add(-2 * robotsKept)
	h1 := &hostRobots{sem: make(chan struct{}, 1), read: old, last: old}
	l.pace = map[string]*hostRobots{"https://site.example": h1}
	h1.sem <- struct{}{} // held, so the call waits on it
	s := &session{owner: l}
	got := make(chan *hostRobots, 1)
	go func() {
		h, ok := s.lockHost(context.Background(), "https://site.example")
		if !ok {
			h = nil
		}
		got <- h
	}()
	// The call has its entry once its hostFor has swept (paceSwept set).
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		l.paceMu.Lock()
		swept := !l.paceSwept.IsZero()
		l.paceMu.Unlock()
		if swept {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the call never looked its host up")
		}
	}
	time.Sleep(20 * time.Millisecond)
	// What the sweep does to an idle entry, with its lock held.
	l.paceMu.Lock()
	delete(l.pace, "https://site.example")
	h1.gone = true
	l.paceMu.Unlock()
	<-h1.sem
	h := <-got
	l.paceMu.Lock()
	current := l.pace["https://site.example"]
	l.paceMu.Unlock()
	if h == nil || h == h1 || h != current {
		t.Fatalf("the call holds %p; the dropped entry is %p, the current one %p", h, h1, current)
	}
	select {
	case h1.sem <- struct{}{}:
	default:
		t.Fatal("the dropped entry's lock was kept")
	}
}
