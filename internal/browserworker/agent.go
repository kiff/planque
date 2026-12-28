package browserworker

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/webbotauth"
)

// Agent is how the hosted browser says who it is (Web Bot Auth): each
// request a session's frames send is signed by the worker, outside Chromium,
// in the same pause that lets it through (never a refused one); its
// User-Agent is Chromium's own with the agent's product token after it; and
// robots.txt, with its crawl-delay, is obeyed for each page a session opens.
// Nothing about the browser is disguised: no navigator, WebGL, canvas or
// client-hint value is changed (TestTheWorkerOverridesNoBrowserValue).
type Agent struct {
	Signer *webbotauth.Signer
	// Token is the product token in the User-Agent and the name robots.txt
	// groups are matched by ("KIFF-agent/1": robots.txt reads "KIFF-agent").
	Token string
	// MinGap is the least time between two pages opened on one host, with
	// no crawl-delay. MaxDelay is the longest crawl-delay honoured (as a
	// pause the taf waits out, retry_after); a site asking for more is
	// treated as not open to the agent.
	MinGap, MaxDelay time.Duration
}

// name is the token's name, without its version, as robots.txt names it.
func (a *Agent) name() string {
	n, _, _ := strings.Cut(a.Token, "/")
	return n
}

// userAgent is the browser's own User-Agent with the agent's product token
// and its directory's origin after it. It's given at launch
// (--user-agent), which keeps the browser's client hints as they are; an
// override over CDP would drop them.
func (a *Agent) userAgent(own string) string {
	return own + " " + a.Token + " (+" + a.Signer.Agent + ")"
}

// MaxCrawlDelay is the longest crawl-delay honoured when the agent sets
// none: up to it, a site's spacing is kept; above it, the site is treated as
// not open to the agent, rather than visited faster than it asks.
const MaxCrawlDelay = 60 * time.Second

// most is the longest crawl-delay the agent honours.
func (a *Agent) most() time.Duration {
	if a.MaxDelay == 0 {
		return MaxCrawlDelay
	}
	return a.MaxDelay
}

// gap is the spacing kept between two pages on a host whose robots.txt asks
// for delay: the delay itself, at least MinGap. A delay above most closes
// the host instead (robotsAllow).
func (a *Agent) gap(delay time.Duration) time.Duration {
	gap := a.MinGap
	if gap == 0 {
		gap = time.Second
	}
	return max(gap, delay)
}

// ownUserAgent is the browser's own User-Agent, read once from a browser
// launched for it and closed.
func (l *Local) ownUserAgent(ctx context.Context, path string) (string, error) {
	l.uaMu.Lock()
	defer l.uaMu.Unlock()
	if l.ua != "" {
		return l.ua, nil
	}
	c, err := launch(ctx, path, "127.0.0.1:9", false)
	if err != nil {
		return "", err
	}
	defer c.stop()
	var v struct {
		UserAgent string `json:"userAgent"`
	}
	if err := c.call(ctx, "", "Browser.getVersion", nil, &v); err != nil {
		return "", err
	}
	if v.UserAgent == "" || strings.ContainsAny(v.UserAgent, "\r\n") {
		return "", errors.New("the browser gave no User-Agent")
	}
	l.ua = v.UserAgent
	return l.ua, nil
}

// requestPaused is the part of Fetch.requestPaused the worker reads.
type requestPaused = assetPaused

// goOn lets a paused request go on: signed, when the session has an agent,
// after robots.txt allowed a page (a Document); a page robots.txt disallows
// is failed, never sent. Every handler that lets a request through comes
// here, so nothing goes on unsigned that could be signed, and nothing
// refused is signed.
func (s *session) goOn(ctx context.Context, sid string, p requestPaused) {
	turn := s.rest.now()
	if turn.resting() {
		s.abortAtRest(sid, p.RequestID)
		return
	}
	// A click that says what its form sends (formhold.go): the tab's pages
	// are held to that mark while it runs.
	why := ""
	if p.ResourceType == "Document" {
		why = s.c.frameAsked(p.FrameID)
	}
	if s.form.blocks(p, s.target, why) {
		s.blocked.Add(1)
		_ = s.c.call(context.WithoutCancel(ctx), sid, "Fetch.failRequest", map[string]any{"requestId": p.RequestID, "errorReason": "BlockedByClient"}, nil)
		return
	}
	// A view act's fence (tree.go): no send goes on while it runs.
	if s.viewBlocks(p.Request.Method, p.Request.URL, p.ResourceType, p.FrameID == s.target) {
		s.blocked.Add(1)
		_ = s.c.call(context.WithoutCancel(ctx), sid, "Fetch.failRequest", map[string]any{"requestId": p.RequestID, "errorReason": "BlockedByClient"}, nil)
		return
	}
	// The send fence (fence.go): no send goes on but the one its person
	// approved, which the form's hold just matched (formyes.go). A step's
	// first held send to one of the session's sites may be kept paused for
	// the person (hold.go), but not beside a form of theirs that went.
	if s.form.owns(p) && s.fence.lets(p.Request.Method, p.Request.URL) {
		s.form.letGo()
		_ = s.proceed(ctx, sid, p, turn)
		return
	}
	went, _ := s.form.yesWent()
	if s.pagesOwn(p) {
		_ = s.proceed(ctx, sid, p, turn)
		return
	}
	if block, first := s.fence.check(p.Request.Method, p.Request.URL, p.Request.HasPostData, !went); block {
		s.form.held(p, s.target)
		if first != nil && s.hold(ctx, sid, p, first) {
			return
		}
		s.blocked.Add(1)
		s.heldBack(p)
		_ = s.c.call(context.WithoutCancel(ctx), sid, "Fetch.failRequest", map[string]any{"requestId": p.RequestID, "errorReason": "BlockedByClient"}, nil)
		return
	}
	_ = s.proceed(ctx, sid, p, turn)
}

// errNotSent is a request proceed failed: robots.txt, or the site's spacing.
var errNotSent = errors.New("the request was refused before it left")

// proceed lets a request the fences passed go on: signed when the session
// has an agent, after robots.txt allowed a page. A held send's release comes
// here too (hold.go), so it goes on as every request does, and nothing else:
// its method, address and body are never given again. It answers whether it
// went on. turn is the session's when its caller let it through: a page goes
// on in that turn or not at all.
func (s *session) proceed(ctx context.Context, sid string, p requestPaused, turn turn) error {
	cont := map[string]any{"requestId": p.RequestID}
	// Global Privacy Control rides every request of a session that sends it
	// (gpcHeaders), signed or not.
	if s.gpc {
		cont["headers"] = gpcHeaders(p.Request.Headers)
	}
	if s.agent == nil {
		return s.c.call(ctx, sid, "Fetch.continueRequest", cont, nil)
	}
	u, err := url.Parse(p.Request.URL)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" {
		return s.c.call(ctx, sid, "Fetch.continueRequest", cont, nil)
	}
	if p.ResourceType == "Document" {
		switch s.robotsAllow(ctx, u, turn) {
		case robotsRested:
			s.abortAtRest(sid, p.RequestID)
			return errNotSent
		case robotsRefuse:
			s.blocked.Add(1)
			s.robotsRefused.Store(true)
			s.log().Info("robots.txt refused a page", slog.String("host", u.Hostname()), slog.String("method", p.Request.Method))
			_ = s.c.call(context.WithoutCancel(ctx), sid, "Fetch.failRequest", map[string]any{"requestId": p.RequestID, "errorReason": "BlockedByClient"}, nil)
			return errNotSent
		case robotsClosed:
			s.blocked.Add(1)
			s.paceClosed.Store(true)
			s.log().Info("robots.txt asks for a longer pause than the agent honours: the site is treated as not open to it", slog.String("host", u.Hostname()))
			_ = s.c.call(context.WithoutCancel(ctx), sid, "Fetch.failRequest", map[string]any{"requestId": p.RequestID, "errorReason": "BlockedByClient"}, nil)
			return errNotSent
		case robotsBusy:
			// The site's spacing doesn't come round within the call's time: said as
			// a pause to wait for (paceWait, its seconds), never as a robots.txt
			// refusal.
			s.paceBusy.Store(true)
			s.log().Info("a page waited past its call's time for the site's spacing", slog.String("host", u.Hostname()))
			_ = s.c.call(context.WithoutCancel(ctx), sid, "Fetch.failRequest", map[string]any{"requestId": p.RequestID, "errorReason": "BlockedByClient"}, nil)
			return errNotSent
		}
	}
	own := p.Request.Headers
	if s.gpc {
		own = withGPC(own)
	}
	cont["headers"] = signedHeaders(own, s.agent.Signer.Request(webbotauth.Authority(u.Scheme, u.Host)))
	return s.c.call(ctx, sid, "Fetch.continueRequest", cont, nil)
}

// withGPC is a request's headers with Sec-GPC: 1, whatever the page set for
// it: the session's choice is the person's, never the page's.
func withGPC(own map[string]string) map[string]string {
	out := make(map[string]string, len(own)+1)
	for k, v := range own {
		if strings.EqualFold(k, "Sec-GPC") {
			continue
		}
		out[k] = v
	}
	out["Sec-GPC"] = "1"
	return out
}

// gpcHeaders is withGPC's headers as Fetch.continueRequest takes them, in
// a stable order.
func gpcHeaders(own map[string]string) []map[string]string {
	return signedHeaders(withGPC(own), nil)
}

// signedHeaders is a request's headers with the signature's added, in a
// stable order; a signature header the page set itself is dropped.
func signedHeaders(own map[string]string, sig map[string]string) []map[string]string {
	out := make([]map[string]string, 0, len(own)+len(sig))
	for k, v := range own {
		switch strings.ToLower(k) {
		case "signature", "signature-input", "signature-agent":
			continue
		}
		out = append(out, map[string]string{"name": k, "value": v})
	}
	for k, v := range sig {
		out = append(out, map[string]string{"name": k, "value": v})
	}
	slices.SortFunc(out, func(a, b map[string]string) int { return strings.Compare(a["name"], b["name"]) })
	return out
}

// agentOnly lets each request a session's frames pause go on, signed: the
// handler for a session with an agent and no other rule (no page hosts, no
// health check). The browser's proxy still holds every request to the
// session's sites.
func (s *session) agentOnly(m cdpMessage) {
	if m.Method != "Fetch.requestPaused" {
		return
	}
	var p requestPaused
	if json.Unmarshal(m.Params, &p) != nil || p.RequestID == "" {
		return
	}
	ctx, cancel := context.WithDeadline(context.Background(), s.pauseDeadline())
	defer cancel()
	s.goOn(ctx, m.SessionID, p)
}

// agentTarget puts a child frame of a session with an agent under the same
// pause; one that can't be is closed. A worker has no Fetch domain: its
// requests go unsigned, never signed falsely.
func (s *session) agentTarget(ctx context.Context, p attachedTarget) bool {
	if p.TargetInfo.Type == "worker" {
		// A dedicated worker's new WebSockets are watched as the page's are
		// during a view act (tree.go).
		s.tree.workers.Store(p.SessionID, true)
		_ = s.c.call(ctx, p.SessionID, "Network.enable", nil, nil)
		return true
	}
	if p.TargetInfo.Type != "iframe" && p.TargetInfo.Type != "page" {
		return true
	}
	err := s.c.call(ctx, p.SessionID, "Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": "*", "requestStage": "Request"}}}, nil)
	if err == nil {
		err = s.c.call(ctx, p.SessionID, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": noServiceWorkerHere}, nil)
	}
	if err == nil {
		return true
	}
	s.log().Warn("a child frame couldn't be signed for: closed", slog.String("target", p.TargetInfo.TargetID), logerr.Err(err))
	if err := s.c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": p.TargetInfo.TargetID}, nil); err != nil {
		_ = s.c.call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": p.SessionID}, nil)
	}
	return false
}

// robotsWait bounds a robots.txt fetch, unless the worker's RobotsWait
// says otherwise.
const robotsWait = 5 * time.Second

// robotsWaitFor is the session's bound on a robots.txt fetch: its worker's
// RobotsWait, else robotsWait.
func (s *session) robotsWaitFor() time.Duration {
	if s.owner != nil && s.owner.RobotsWait > 0 {
		return s.owner.RobotsWait
	}
	return robotsWait
}

// hostRobots is one host's robots.txt and when a page was last opened on
// it, kept by the worker for every session (planque starts a session per
// call, so a session's own would space nothing between calls). sem guards
// it all: it's taken with the call's deadline (a call that can't get it in
// time is busy, not late), held while robots.txt is read and while a page's
// slot is reserved, and let go before the page waits for its slot, so pages
// on one host go one after another without one call holding up another's
// answer.
type hostRobots struct {
	sem   chan struct{}
	rules robotsRules
	// none: the host's robots.txt couldn't be reached (a 5xx, or no
	// answer): every page is disallowed until it's read again (RFC 9309
	// 2.3.1.4).
	none bool
	// read is when robots.txt was read; zero, not yet.
	read time.Time
	last time.Time
	// gone: the sweep dropped this entry from the worker's map (set with
	// sem held). A caller that took sem after the sweep goes back to the
	// map for the host's current entry, so two pages are never spaced on
	// two entries for one host.
	gone bool
}

// robotsKept is how long a host's robots.txt is kept before it's read
// again; a failed read is kept for robotsRetry.
const (
	robotsKept  = time.Hour
	robotsRetry = time.Minute
)

// hostFor is host's shared state: the worker's, kept across sessions; a
// session with no worker (a unit test) keeps its own.
func (s *session) hostFor(host string) *hostRobots {
	mu, m := &s.robotsMu, &s.robots
	if s.owner != nil {
		mu, m = &s.owner.paceMu, &s.owner.pace
	}
	mu.Lock()
	defer mu.Unlock()
	if *m == nil {
		*m = map[string]*hostRobots{}
	}
	if s.owner != nil {
		s.owner.sweepPace(*m)
	}
	h := (*m)[host]
	if h == nil {
		h = &hostRobots{sem: make(chan struct{}, 1)}
		(*m)[host] = h
	}
	return h
}

// lockHost takes host's entry's sem, within ctx: false when ctx ran out
// first. An entry the sweep dropped between hostFor and the lock is let go,
// and the host's current one taken instead.
func (s *session) lockHost(ctx context.Context, host string) (*hostRobots, bool) {
	for {
		h := s.hostFor(host)
		select {
		case h.sem <- struct{}{}:
		case <-ctx.Done():
			return nil, false
		}
		if !h.gone {
			return h, true
		}
		<-h.sem
	}
}

// What robotsAllow answers: the page may go on, robots.txt refuses it, or
// the host's spacing didn't come round before the call's time ran out.
type robotsAnswer int

const (
	robotsGo robotsAnswer = iota
	robotsRefuse
	robotsBusy
	// robotsClosed: the host's crawl-delay is longer than the agent honours.
	robotsClosed
	// robotsRested: the session went to rest since its page was let through
	// (rest.go). A plain read's never does.
	robotsRested
)

// robotsAllow reads u's host's robots.txt (kept by the worker for
// robotsKept), says whether it allows u, and when it does, waits until the
// host's spacing (its crawl-delay, at least the agent's MinGap) has passed
// since the last page opened there by any session of this worker. turn is
// the session's when the page was let through: it goes on in that one.
func (s *session) robotsAllow(ctx context.Context, u *url.URL, turn turn) robotsAnswer {
	h, ok := s.lockHost(ctx, webbotauth.Authority(u.Scheme, u.Host))
	if !ok {
		s.paceWait.Store(1)
		return robotsBusy
	}
	held := true
	release := func() {
		if held {
			<-h.sem
			held = false
		}
	}
	defer release()
	// The session went to rest while the page waited for the host: the pace
	// the rest handed back (rest.go) is read under this lock, so the page
	// takes no slot after it.
	if s.rest.now() != turn {
		return robotsRested
	}
	keep := robotsKept
	if h.none {
		keep = robotsRetry
	}
	if h.read.IsZero() || time.Since(h.read) > keep {
		// robots.txt is read on its own time, not the call's: a call that
		// ends mid-read mustn't leave every later call refused (as "couldn't
		// be read") for robotsRetry.
		rules, none := s.fetchRobots(context.WithoutCancel(ctx), u)
		if none && s.rest.now() != turn {
			// The rest cut the read: that says nothing of the host.
			return robotsRested
		}
		h.rules, h.none, h.read = rules, none, time.Now()
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	if h.none || !h.rules.allows(path) {
		return robotsRefuse
	}
	if h.rules.delay > s.agent.most() {
		return robotsClosed
	}
	// The page's slot: the host's spacing after the last one reserved.
	slot := time.Now()
	if next := h.last.Add(s.agent.gap(h.rules.delay)); !h.last.IsZero() && next.After(slot) {
		slot = next
	}
	wait := time.Until(slot)
	// A pause the call can't wait out is answered at once with its length,
	// for the taf to wait and open the page again; the slot stays free.
	if deadline, ok := ctx.Deadline(); ok && wait > 0 && time.Until(deadline) < wait {
		s.paceWait.Store(int64((wait + time.Second - 1) / time.Second))
		return robotsBusy
	}
	h.last = slot
	release()
	if wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			s.paceWait.Store(1)
			return robotsBusy
		}
	}
	// The slot was reserved among pages that others have added to since.
	if s.rest.now() != turn {
		return robotsRested
	}
	return robotsGo
}

// fetchRobots reads a host's robots.txt through the session's own proxy (so
// the session's sites bound it, as they bound the browser), signed like the
// browser's requests. A 4xx means no rules (all allowed); a 5xx, or no
// answer, means none could be read, and nothing is allowed (RFC 9309
// 2.3.1.3 and 2.3.1.4). Either is logged.
func (s *session) fetchRobots(ctx context.Context, u *url.URL) (robotsRules, bool) {
	ctx, cancel := context.WithTimeout(ctx, s.robotsWaitFor())
	defer cancel()
	ru := url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/robots.txt"}
	req, err := http.NewRequestWithContext(ctx, "GET", ru.String(), nil)
	if err != nil {
		return robotsRules{}, true
	}
	for k, v := range s.agent.Signer.Request(webbotauth.Authority(u.Scheme, u.Host)) {
		req.Header.Set(k, v)
	}
	if s.ua != "" {
		req.Header.Set("User-Agent", s.ua)
	}
	res, err := s.robotsClient().Do(req)
	if err != nil {
		s.log().Info("robots.txt not reached: the host's pages are refused for the session", slog.String("host", u.Hostname()), logerr.Err(err))
		return robotsRules{}, true
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode >= 500:
		s.log().Info("robots.txt answered an error: the host's pages are refused for the session", slog.String("host", u.Hostname()), slog.Int("status", res.StatusCode))
		return robotsRules{}, true
	case res.StatusCode >= 400:
		s.log().Info("no robots.txt: the host's pages are allowed", slog.String("host", u.Hostname()), slog.Int("status", res.StatusCode))
		return robotsRules{}, false
	case res.StatusCode >= 300:
		// Redirects are followed by the client (up to five, RFC 9309); one
		// left over is no robots.txt read.
		return robotsRules{}, true
	}
	return parseRobots(res.Body, s.agent.name()), false
}

// robotsClient is the session's client for robots.txt, through the
// browser's own proxy.
func (s *session) robotsClient() *http.Client {
	s.robotsMu.Lock()
	defer s.robotsMu.Unlock()
	if s.robotsHTTP == nil {
		via, _ := url.Parse("http://" + s.proxyAddr)
		tr := &http.Transport{Proxy: http.ProxyURL(via), ResponseHeaderTimeout: s.robotsWaitFor()}
		// The worker's own read: a view act's hold on new connections lets it
		// through, so a robots.txt read during an act isn't a failed one.
		if s.proxy != nil {
			tr.ProxyConnectHeader = s.proxy.Own()
		}
		if s.owner != nil && s.owner.AllowLocal {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // tests' TLS servers only
		}
		s.robotsHTTP = &http.Client{Transport: tr, Timeout: s.robotsWaitFor(), CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("robots.txt redirected too often")
			}
			// The client carries the first request's headers on: a signature is
			// for its own authority, so a redirect to another host is signed
			// anew for that host, never handed the first one's.
			if r.URL.Host != via[len(via)-1].URL.Host {
				for k, v := range s.agent.Signer.Request(webbotauth.Authority(r.URL.Scheme, r.URL.Host)) {
					r.Header.Set(k, v)
				}
			}
			return nil
		}}
	}
	return s.robotsHTTP
}

// agentMost is the longest crawl-delay the session's agent honours.
func (s *session) agentMost() time.Duration {
	if s.agent == nil {
		return MaxCrawlDelay
	}
	return s.agent.most()
}

// pauseDeadline is how long a paused request may wait for robots.txt and
// the site's spacing: the running call's deadline, so a pause the call
// can't wait out is answered at once (robotsBusy with its seconds), never
// waited past the call; with no call running (a page's own late request),
// robots.txt's read plus the longest honoured spacing.
func (s *session) pauseDeadline() time.Time {
	d := time.Now().Add(s.robotsWaitFor() + s.agentMost() + 5*time.Second)
	if until := s.callUntil.Load(); until > 0 && time.Unix(0, until).Before(d) {
		d = time.Unix(0, until)
	}
	return d
}

// sweepPace drops, at most every robotsKept, each host entry idle for longer
// than robotsKept (its robots.txt due to be read again anyway, its last page
// long past any spacing) and not in use, so the worker's map holds only the
// sites visited lately. Called with paceMu held.
func (l *Local) sweepPace(m map[string]*hostRobots) {
	now := time.Now()
	if now.Sub(l.paceSwept) < robotsKept {
		return
	}
	l.paceSwept = now
	for host, h := range m {
		select {
		case h.sem <- struct{}{}:
		default:
			continue // in use
		}
		if now.Sub(h.read) > robotsKept && now.Sub(h.last) > robotsKept {
			delete(m, host)
			h.gone = true
		}
		<-h.sem
	}
}
