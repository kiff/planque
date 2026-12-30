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
	"github.com/kiff/planque/internal/browserworker"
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
	return s.workerStateKept(ctx, workerCheckFor)
}

// workerStateKept is workerState with a check that found no worker kept for
// down at most.
func (s *Server) workerStateKept(ctx context.Context, down time.Duration) (string, int) {
	return workerStateOf(ctx, s.Browser, &s.worker, down)
}

// plainWorker is the worker a plain read starts on, with its state: the
// worker for plain reads alone (PlainBrowser) when one is set, else the
// browser worker, as before.
func (s *Server) plainWorker(ctx context.Context) (browser.Worker, string, int) {
	if s.PlainBrowser != nil {
		state, n := workerStateOf(ctx, s.PlainBrowser, &s.plainWorkerCheck, workerCheckFor)
		return s.PlainBrowser, state, n
	}
	state, n := s.workerState(ctx)
	return s.Browser, state, n
}

// stateOf is the state of w, the worker a session starts on: the plain worker's own check for PlainBrowser, else
// the browser worker's.
func (s *Server) stateOf(ctx context.Context, w browser.Worker) (string, int) {
	if s.PlainBrowser != nil && w == s.PlainBrowser {
		return workerStateOf(ctx, w, &s.plainWorkerCheck, workerCheckFor)
	}
	return s.workerState(ctx)
}

// workerStateOf is w's state, kept in c for a minute, or down at most when
// it was found unreachable; "" when w can't report one.
func workerStateOf(ctx context.Context, w browser.Worker, c *workerCheck, down time.Duration) (string, int) {
	r, ok := w.(contractReader)
	if w == nil || !ok {
		return "", 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := workerCheckFor
	if c.state == workerUnreachable {
		keep = down
	}
	if c.state != "" && time.Since(c.at) < keep {
		return c.state, c.contract
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var n int
	var err error
	commit := ""
	if b, ok := w.(buildReader); ok {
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

// unfenced is the refusal for an act that can send (a step, a pay) in a
// hosted session whose worker isn't known to hold its sends: a worker older
// than browser.FenceContract runs every click unfenced, with no sign, so
// nothing that can send runs on it. One whose contract can't be read is
// treated the same. Nil when the worker holds its sends, for the owner's
// Chrome (its sends are the owner's browser's), and for a worker that
// reports no contract because it runs in this process, built with this
// planque's fence (browserworker.Local). A check that found no worker isn't
// kept here: this call's own session is open on one, so it's asked again.
func (s *Server) unfenced(ctx context.Context, sess browser.Session) map[string]any {
	if _, chrome := sess.(*chromeSession); chrome {
		return nil
	}
	if _, reads := s.Browser.(contractReader); !reads {
		return nil
	}
	state, n := s.workerStateKept(ctx, 0)
	if state == workerCurrent && n >= browser.FenceContract {
		return nil
	}
	s.log().WarnContext(ctx, "a step refused: the browser worker isn't known to hold its sends", slog.String("worker", state), slog.Int("worker_contract", n), slog.Int("fence_contract", browser.FenceContract))
	return browserRefusal(browser.CodeUnfenced, "planque's browser isn't known to hold a page's sends (it runs older code, or can't say which), so no step runs on it and nothing was sent; it needs redeploying", false)
}

// workerBusyWait is how long a taf is told to wait when the hosted worker
// refuses a session's start as busy: each task serves one session, and a
// fresh task keeps a site's spacing for the longest crawl-delay before its
// first (browserworker.Server.NotBefore), so a start is taken after that.
const workerBusyWait = browserworker.MaxCrawlDelay

// startRefused is the refusal for a hosted session that didn't start. A
// worker busy with its one session, or a fresh one still keeping a site's
// spacing, is a wait: answered as browser_busy with when to try again, which
// a taf waits out, and never as the browser being down. Anything else is
// browserDown's.
func (s *Server) startRefused(ctx context.Context, g *Grant, tool string, err error) map[string]any {
	if w := (*lineWait)(nil); errors.As(err, &w) {
		endingOf(ctx).busy = w.Why
		s.log().InfoContext(ctx, "browser waiting in line", slog.String("grant", g.ID), slog.String("tool", tool), slog.Int("place", w.Place))
		return lineRefusal(w)
	}
	if cr := (*creditsRefusal)(nil); errors.As(err, &cr) {
		return creditsRefusalResult(cr)
	}
	var settling *browser.SettlingError
	if errors.As(err, &settling) {
		s.log().InfoContext(ctx, "browser settling", slog.String("grant", g.ID), slog.String("tool", tool), slog.Int("retry_after", settling.RetryAfter))
		endingOf(ctx).busy = busySettling
		return settlingRefusal(settling)
	}
	if errors.Is(err, browser.ErrWorkerBusy) {
		endingOf(ctx).busy = busyTask
		s.log().WarnContext(ctx, "browser busy", slog.String("grant", g.ID), slog.String("tool", tool), slog.Int("retry_after", int(workerBusyWait/time.Second)))
		return workerBusyRefusal(workerBusyWait)
	}
	return s.browserDown(ctx, g, tool, "the browser couldn't be started", err)
}

// workerBusyRefusal is a call refused because the hosted browser is between
// sessions: nothing was sent, and the taf is told when to try again.
func workerBusyRefusal(wait time.Duration) map[string]any {
	secs := max(int(wait.Round(time.Second)/time.Second), 1)
	r := browserRefusal(browser.CodeBrowserBusy, fmt.Sprintf("the hosted browser is getting a fresh session ready; try again in about %d seconds", secs), false)
	r["structuredContent"].(map[string]any)["retry_after"] = secs
	return r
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
		endingOf(ctx).busy = busyPages
		r := browserRefusal(browser.CodeBrowserBusy, fmt.Sprintf("the site asks for a pause between pages (its robots.txt crawl-delay); open the page again in about %d seconds", paced.RetryAfter), false)
		r["structuredContent"].(map[string]any)["retry_after"] = paced.RetryAfter
		return r
	}
	// A start the worker wasn't ready for, right after the last session
	// ended: the browser is getting ready, never down (browser_settle.go).
	// Today every start's error is answered by startRefused first, which says
	// this itself; this stays so a settling error that reaches here by
	// another path is never said as the browser being down.
	var settling *browser.SettlingError
	if errors.As(err, &settling) {
		s.log().InfoContext(ctx, "browser settling", slog.String("grant", g.ID), slog.String("tool", tool), slog.String("what", what), slog.Int("retry_after", settling.RetryAfter))
		endingOf(ctx).busy = busySettling
		return settlingRefusal(settling)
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
