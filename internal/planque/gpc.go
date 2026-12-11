package planque

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// gpcFresh is how long an answer from tafs cloud is used again: a choice
// turned off stops the signal within it, at the next session.
const gpcFresh = time.Minute

// gpcKept bounds the answers held at once, as picturesKept does.
const gpcKept = 10000

// GPC reads whether an account's hosted browser sends Global Privacy
// Control, from tafs cloud's one read-only route for it: GET URL/{tenant}
// with planque's bearer Key (the picture read's), answered {"gpc":
// true|false} and nothing else. tafs cloud says true only with the
// account's signed yes to the current words and the choice on. The tenant
// is always the grant's own. Anything but a 200 with exactly that answer (a
// 503, a 401, a timeout, a redirect, another shape) is no, and so is a nil
// GPC or one with no URL or key: nothing is sent until tafs says yes. An
// answer is used again for at most gpcFresh; a failure isn't kept.
type GPC struct {
	URL    string
	Key    func(context.Context) (string, error)
	Client *http.Client
	Now    func() time.Time

	mu   sync.Mutex
	seen map[string]picturesAnswer
}

func (g *GPC) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Yes is whether tenant's hosted browser sends Global Privacy Control now.
func (g *GPC) Yes(ctx context.Context, tenant string) bool {
	if g == nil || tenant == "" {
		return false
	}
	now := g.now()
	g.mu.Lock()
	if a, ok := g.seen[tenant]; ok && now.Sub(a.at) >= 0 && now.Sub(a.at) < gpcFresh {
		g.mu.Unlock()
		return a.yes
	}
	g.mu.Unlock()
	yes, ok := readYes(ctx, g.URL, g.Key, g.Client, tenant, "gpc")
	if !ok {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.seen = map[string]picturesAnswer{}
	}
	if len(g.seen) >= gpcKept {
		for t, a := range g.seen {
			if now.Sub(a.at) >= gpcFresh || now.Sub(a.at) < 0 {
				delete(g.seen, t)
			}
		}
		if len(g.seen) >= gpcKept {
			clear(g.seen)
		}
	}
	g.seen[tenant] = picturesAnswer{yes: yes, at: now}
	return yes
}
