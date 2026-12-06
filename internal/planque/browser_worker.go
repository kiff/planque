package planque

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
)

// The browser worker's contract. planque's worker is deployed on its own
// (deploy/browserworker/aws.sh), not with planque's code, so the two can
// drift: a worker older than planque refuses what planque sends, and every
// browser call fails. planque says so in three places: one log line on every
// browser_unavailable, the refusal's words, and /healthz's "browser", which
// planque's deploy reads and fails on.

// contractReader is a worker that reports its contract (browser.Client).
type contractReader interface {
	WorkerContract(ctx context.Context) (int, error)
}

// buildReader is a worker that also says the commit it was built from.
type buildReader interface {
	WorkerBuild(ctx context.Context) (int, string, error)
}

// Worker states, as /healthz says them.
const (
	workerCurrent     = "current"     // the worker speaks this planque's contract or a newer one
	workerOlder       = "older"       // the worker is older than this planque: redeploy it
	workerUnreachable = "unreachable" // the worker didn't answer
)

// workerCheckFor is how long a worker check is kept, per process: /healthz
// is public, so it asks the worker at most once a minute.
const workerCheckFor = time.Minute

type workerCheck struct {
	mu       sync.Mutex
	state    string
	contract int
	at       time.Time
	// commit is the commit the worker says it was built from ("" when it
	// doesn't say).
	commit string
}

// workerState is the worker's state, checked at most once a minute, or ""
// when there is no worker or it can't report one.
func (s *Server) workerState(ctx context.Context) (string, int) {
	r, ok := s.Browser.(contractReader)
	if s.Browser == nil || !ok {
		return "", 0
	}
	c := &s.worker
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != "" && time.Since(c.at) < workerCheckFor {
		return c.state, c.contract
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var n int
	var err error
	commit := ""
	if b, ok := s.Browser.(buildReader); ok {
		n, commit, err = b.WorkerBuild(ctx)
	} else {
		n, err = r.WorkerContract(ctx)
	}
	switch {
	case err != nil:
		c.state = workerUnreachable
	case n < browser.Contract:
		c.state = workerOlder
	default:
		c.state = workerCurrent
	}
	c.contract, c.commit, c.at = n, commit, time.Now()
	return c.state, n
}

// workerCommit is the commit the worker last said it was built from, as
// workerState read it ("" when it hasn't said).
func (s *Server) workerCommit() string {
	s.worker.mu.Lock()
	defer s.worker.mu.Unlock()
	return s.worker.commit
}

// browserDown is the refusal for a browser that couldn't start or open a
// page, said once in the log with the worker's own words (never a key): what
// failed, for which grant and tool, and the worker's contract when it's
// older than this planque, which the words then say too.
func (s *Server) browserDown(ctx context.Context, g *Grant, tool, what string, err error) map[string]any {
	// A site's crawl-delay the call couldn't wait out: a pause, answered as
	// busy with when to try again, never as the browser being down.
	var paced *browser.PacedError
	if errors.As(err, &paced) {
		r := browserRefusal(browser.CodeBrowserBusy, fmt.Sprintf("the site asks for a pause between pages (its robots.txt crawl-delay); open the page again in about %d seconds", paced.RetryAfter), false)
		r["structuredContent"].(map[string]any)["retry_after"] = paced.RetryAfter
		return r
	}
	why := what + ": " + err.Error()
	attrs := []any{slog.String("grant", g.ID), slog.String("tool", tool), slog.String("what", what), logerr.Err(err)}
	if state, n := s.workerState(ctx); state != "" {
		attrs = append(attrs, slog.String("worker", state), slog.Int("worker_contract", n), slog.Int("contract", browser.Contract))
		if state == workerOlder {
			why += " (planque's browser runs older code than planque, contract " + strconv.Itoa(n) + " of " + strconv.Itoa(browser.Contract) + ": it needs redeploying)"
		}
	}
	s.log().WarnContext(ctx, "browser unavailable", attrs...)
	return browserRefusal(browser.CodeBrowserDown, why, false)
}
