package planque

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kiff/planque/internal/browserworker"
	"github.com/kiff/planque/internal/egress"
)

// robots.txt holds in the owner's Chrome too: it's the person's browser,
// but an agent drives it, so planque keeps the rules of a user-triggered
// agent. Before a call in the owner's Chrome, planque reads the site's
// robots.txt for KIFF-User (the user-triggered counterpart of the hosted
// browser's KIFF-agent) and refuses a page it disallows, with words the taf
// passes on. As RFC 9309 says: a 4xx is no rules (all allowed); a 5xx or
// no answer is nothing allowed for now.

// userAgentToken is the name robots.txt groups the owner's Chrome by.
const userAgentToken = "KIFF-User"

// CodeRobotsRefused: the site's robots.txt doesn't allow the page.
const CodeRobotsRefused = "robots_refused"

// robotsKept is how long a host's robots.txt is kept before it's read again.
const robotsKept = 10 * time.Minute

// robotsMax bounds the read (RFC 9309 asks for at least 500 KiB).
const robotsMax = 512 << 10

type robotsEntry struct {
	status int
	body   []byte
	at     time.Time
}

// robotsCache is the robots.txt planque read per host, for robotsKept.
type robotsCache struct {
	mu    sync.Mutex
	hosts map[string]robotsEntry
}

// robotsGet reads https://host/robots.txt from public addresses only,
// following up to five redirects (RFC 9309) on the same scheme. It answers
// the status and at most robotsMax of the body. Tests replace it
// (Server.RobotsGet).
func robotsGet(ctx context.Context, host string) (int, []byte, error) {
	c := egress.Client(5 * time.Second)
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/robots.txt", nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", userAgentToken+"/1 (+https://agent.kiff.dev)")
	res, err := c.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, robotsMax))
	return res.StatusCode, b, err
}

// chromeRobotsRefusal says why robots.txt doesn't let the owner's Chrome
// open raw for a taf, or "".
func (s *Server) chromeRobotsRefusal(ctx context.Context, raw string) (string, string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", "" // the address's own checks refuse it
	}
	host := strings.ToLower(u.Host)
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	e := s.robotsFor(ctx, host)
	switch {
	case e.status >= 500 || e.status == 0:
		return CodeRobotsRefused, "planque couldn't read " + host + "'s robots.txt just now, so the page isn't opened for an agent: try again in a few minutes, and tell the person if it still can't be read"
	case e.status >= 400:
		return "", "" // no robots.txt: all allowed
	case e.status >= 300:
		return CodeRobotsRefused, host + "'s robots.txt couldn't be read (too many redirects), so the page isn't opened for an agent: tell the person"
	}
	if !browserworker.RobotsAllows(bytes.NewReader(e.body), userAgentToken, path) {
		return CodeRobotsRefused, host + "'s robots.txt doesn't allow an agent (" + userAgentToken + ") on this page, so it isn't opened: don't look for a way around it; tell the person, who can open it themselves"
	}
	return "", ""
}

// robotsFor is host's robots.txt, read at most once per robotsKept; a read
// that failed is kept for a minute, so a down site isn't asked on every call.
func (s *Server) robotsFor(ctx context.Context, host string) robotsEntry {
	now := s.now()
	s.robots.mu.Lock()
	if e, ok := s.robots.hosts[host]; ok {
		keep := robotsKept
		if e.status == 0 || e.status >= 500 {
			keep = time.Minute
		}
		if now.Sub(e.at) < keep {
			s.robots.mu.Unlock()
			return e
		}
	}
	s.robots.mu.Unlock()
	get := s.RobotsGet
	if get == nil {
		get = robotsGet
	}
	status, body, err := get(ctx, host)
	if err != nil {
		status, body = 0, nil
	}
	e := robotsEntry{status: status, body: body, at: now}
	s.robots.mu.Lock()
	if s.robots.hosts == nil {
		s.robots.hosts = map[string]robotsEntry{}
	}
	s.robots.hosts[host] = e
	s.robots.mu.Unlock()
	return e
}
