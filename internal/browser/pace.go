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
	// Sent is each host this session opened a page on, as planque saw it:
	// the URL an open asked for and the page each answer names, with the
	// time before the call was sent. A page the worker never opened (an
	// open refused, a step that failed) isn't one: no page there means no
	// spacing to keep.
	Sent() Pace
}

// sentHosts records Sent.
type sentHosts struct {
	mu sync.Mutex
	at Pace
}

// note records u's host, at t, if later than the host's last.
func (s *sentHosts) note(u string, t time.Time) {
	k := PaceKey(u)
	if k == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.at == nil {
		s.at = Pace{}
	}
	if ms := t.UnixMilli(); ms > s.at[k] {
		s.at[k] = ms
	}
}

// noteRaw records the page URL a raw answer names (a tree read's or a view
// act's: {url} or {page: {url}}).
func (s *sentHosts) noteRaw(raw json.RawMessage, t time.Time) {
	var a struct {
		URL  string `json:"url"`
		Page struct {
			URL string `json:"url"`
		} `json:"page"`
	}
	if json.Unmarshal(raw, &a) == nil {
		s.note(a.URL, t)
		s.note(a.Page.URL, t)
	}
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
