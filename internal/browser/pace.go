package browser

import (
	"context"
	"encoding/json"
	"net/url"
	"sync"
	"time"

	"github.com/kiff/planque/internal/webbotauth"
)

// Pace is when the last page opened on each host, as the hosted worker keeps
// it for a site's spacing (its robots.txt crawl-delay, at least the agent's
// least gap): the host's authority (webbotauth.Authority) → Unix
// milliseconds. One worker task keeps it in memory; with more than one task,
// planque hands it from one session to the next (planque's
// browser_pace.go), so a site's spacing holds whichever task serves.
type Pace map[string]int64

// PaceHosts is the most hosts a pace handed on holds: a session reaches the
// grant's few sites, so more is never a real pace.
const PaceHosts = 256

// PaceHostMax is the longest host a pace names.
const PaceHostMax = 300

// PaceKey is the host u is a page on, as a pace names it; "" for a URL
// that isn't a web page's.
func PaceKey(u string) string {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
		return ""
	}
	return webbotauth.Authority(p.Scheme, p.Host)
}

// Paced is a session that hands its pace on: the hosted worker's.
type Paced interface {
	// ClosePace is Close, with the worker's pace after the session.
	ClosePace(ctx context.Context) ([]byte, Pace, error)
	// Sent is each host this session arrived on, as planque saw it, with
	// the time before the call that loaded its first page there: an open's
	// URL and the page it answers, and the page of a step that took the
	// session to another host. The worker spaces each of those loads after
	// that time, so its pace names the host no earlier. A read, a view act
	// or a step that stays on the host isn't noted: a page script can move
	// within a host without a load the worker spaces. A page the worker
	// never loaded (an open or a step that failed) isn't one either.
	Sent() Pace
}

// Continuing is a session whose worker says, as it closes, whether it takes
// another start. A worker that doesn't say has ended with the session.
type Continuing interface {
	// GoesOn is true once the session is closed and its worker said it goes
	// on: the session ran no browser, or the worker serves many.
	GoesOn() bool
}

// sentHosts records Sent, and the host of the last page any answer named.
type sentHosts struct {
	mu   sync.Mutex
	at   Pace
	host string
}

// arrived records u's host at t, unless the session arrived there before.
func (s *sentHosts) arrived(u string, t time.Time) {
	k := PaceKey(u)
	if k == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.at == nil {
		s.at = Pace{}
	}
	if _, ok := s.at[k]; !ok {
		s.at[k] = t.UnixMilli()
	}
}

// saw records the page an answer named, as the one the session is on.
func (s *sentHosts) saw(u string) {
	if u == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.host = PaceKey(u)
}

// sawRaw records the page a raw answer names (a tree read's or a view
// act's), as saw.
func (s *sentHosts) sawRaw(raw json.RawMessage) {
	var a struct {
		URL  string `json:"url"`
		Page struct {
			URL string `json:"url"`
		} `json:"page"`
	}
	if json.Unmarshal(raw, &a) == nil {
		s.saw(a.URL)
		s.saw(a.Page.URL)
	}
}

// last is the host of the last page an answer named.
func (s *sentHosts) last() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.host
}

func (s *sentHosts) copy() Pace {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Pace{}
	for k, v := range s.at {
		out[k] = v
	}
	return out
}
