package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// picturesFresh is how long an answer from tafs cloud is used again: a
// withdrawn yes stops pictures within it.
const picturesFresh = time.Minute

// picturesKept bounds the answers held at once; past it, the stale ones go,
// and if none is stale, all of them.
const picturesKept = 10000

// Pictures reads whether an account's AI consent covers pictures, from tafs
// cloud's one read-only route for it: GET URL/{tenant} with a bearer Key,
// answered {"pictures": true|false} and nothing else. The tenant is always
// the grant's own, never a tool's or the agent's. Anything but a 200 with
// exactly that
// answer (a 503, a 401, a timeout, a redirect, another shape) is no, and so
// is a nil Pictures or one with no URL or key: pictures are off until tafs
// says yes. An answer is used again for at most picturesFresh; a failure
// isn't kept, so the next ask reads again.
type Pictures struct {
	URL    string
	Key    func(context.Context) (string, error)
	Client *http.Client
	Now    func() time.Time

	mu   sync.Mutex
	seen map[string]picturesAnswer
}

type picturesAnswer struct {
	yes bool
	at  time.Time
}

func (p *Pictures) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Yes is whether tenant's AI consent covers pictures now.
func (p *Pictures) Yes(ctx context.Context, tenant string) bool {
	if p == nil || tenant == "" {
		return false
	}
	now := p.now()
	p.mu.Lock()
	if a, ok := p.seen[tenant]; ok && now.Sub(a.at) >= 0 && now.Sub(a.at) < picturesFresh {
		p.mu.Unlock()
		return a.yes
	}
	p.mu.Unlock()
	yes, ok := p.read(ctx, tenant)
	if !ok {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.seen == nil {
		p.seen = map[string]picturesAnswer{}
	}
	if len(p.seen) >= picturesKept {
		for t, a := range p.seen {
			if now.Sub(a.at) >= picturesFresh || now.Sub(a.at) < 0 {
				delete(p.seen, t)
			}
		}
		if len(p.seen) >= picturesKept {
			clear(p.seen)
		}
	}
	p.seen[tenant] = picturesAnswer{yes: yes, at: now}
	return yes
}

// read asks tafs cloud once; ok is false for anything that isn't an answer.
func (p *Pictures) read(ctx context.Context, tenant string) (yes, ok bool) {
	u, err := url.Parse(p.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || p.Key == nil {
		return false, false
	}
	key, err := p.Key(ctx)
	if err != nil || key == "" {
		return false, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.URL, "/")+"/"+url.PathEscape(tenant), nil)
	if err != nil {
		return false, false
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	hc := p.Client
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Second}
	}
	client := *hc
	// The key is for that one route: never sent on to wherever a redirect
	// points.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return false, false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false, false
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<10+1))
	if err != nil || len(raw) > 1<<10 {
		return false, false
	}
	// One "pictures" only: an answer that names it twice reads two ways.
	if bytes.Count(raw, []byte(`"pictures"`)) != 1 {
		return false, false
	}
	var answer struct {
		Pictures *bool `json:"pictures"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&answer) != nil || answer.Pictures == nil || d.More() {
		return false, false
	}
	return *answer.Pictures, true
}
