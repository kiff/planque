package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/kiff/planque/internal/trace"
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
	return readYes(ctx, p.URL, p.Key, p.Client, tenant, "pictures")
}

// readYes asks one of tafs cloud's read-only routes for planque once: GET
// base/{tenant} with the bearer key, answered {field: true|false} and nothing
// else (yesAnswer). ok is false for anything that isn't that answer.
func readYes(ctx context.Context, base string, keyOf func(context.Context) (string, error), hc *http.Client, tenant, field string) (yes, ok bool) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || keyOf == nil {
		return false, false
	}
	key, err := keyOf(ctx)
	if err != nil || key == "" {
		return false, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/"+url.PathEscape(tenant), nil)
	if err != nil {
		return false, false
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	// The request's trace onward to tafs cloud, ours: ids only.
	if tp := trace.Header(ctx); tp != "" {
		req.Header.Set(trace.HeaderName, tp)
	}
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
	return yesAnswer(raw, field)
}

// pictureAnswer reads exactly {"pictures": true|false} and nothing else,
// token by token: an object, one key that is "pictures" byte for byte once
// decoded, a JSON boolean, the object's end and the input's. A decoder that
// fills a struct matches a key in any case and keeps the last of two, so
// {"pictures":false,"PICTURES":true} would read as yes; read here, it and
// every other second key, case or escape are no.
func pictureAnswer(raw []byte) (yes, ok bool) {
	return yesAnswer(raw, "pictures")
}

// yesAnswer reads exactly {field: true|false}, as pictureAnswer reads
// {"pictures": …}.
func yesAnswer(raw []byte, field string) (yes, ok bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return false, false
	}
	if t, err := d.Token(); err != nil || t != field {
		return false, false
	}
	t, err := d.Token()
	answer, isBool := t.(bool)
	if err != nil || !isBool {
		return false, false
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') {
		return false, false
	}
	if _, err := d.Token(); err != io.EOF {
		return false, false
	}
	return answer, true
}
