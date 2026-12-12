package planque

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/browserworker"
	"github.com/kiff/planque/internal/store"
)

// A call that comes right after another, the follow-on call. The hosted
// worker serves one session in a task's life: when a session ends, its task
// ends, and a fresh one starts. That takes about a minute, and the fresh task
// then waits out the longest spacing (browserworker.MaxCrawlDelay) before it
// takes a session. A taf's second call in one message (a read, then the open
// that reaches a pay button) lands in that gap. It finds no task to reach, or
// one still stopping, or the fresh one still settling.
//
// So a start that finds no task ready waits for one, within the call: up to
// browserSettleWait, and never so late that the run can't finish before the
// request's own deadline (browserRunNeeds). KIFF waits kiffForwardTimeout for
// a tool's answer, so the wait can't cover the whole gap. A start still not
// taken after the wait fails closed, with nothing sent. It says the browser
// is getting ready, with when to try again (browser_busy, reason settling,
// retry_after), when the worker says so, or when planque itself ended a
// hosted session within browserFreshWorker. The taf's own busy retry then
// calls again. Any other start that finds no task stays the browser being
// down, as before: only a recent end tells the gap from an outage.

var (
	// browserSettleWait is the longest a start waits for a task within its
	// call; browserSettlePoll, how often it asks again.
	browserSettleWait = 15 * time.Second
	browserSettlePoll = time.Second
)

// browserFreshWorker is how long after a hosted session's end its fresh task
// may still not take a session: about a minute to start, then the longest
// spacing.
const browserFreshWorker = 90*time.Second + browserworker.MaxCrawlDelay

// The record of the last hosted session planque ended, beside the warm
// browser's (pkBrowsers): any account's, as the worker is shared.
const skBrowsersEnded = "ENDED"

// browserEndedRecord is when planque last ended a hosted session (Unix ms).
type browserEndedRecord struct {
	At int64 `json:"at"`
}

// noteHostedEnd records that planque has just ended a hosted session. A
// record that can't be written leaves the gap looking like an outage, as
// before: never a wait planque can't vouch for.
func (s *Server) noteHostedEnd(ctx context.Context) {
	now := s.now()
	doc, err := json.Marshal(browserEndedRecord{At: now.UnixMilli()})
	if err != nil {
		return
	}
	_ = s.KV.Put(ctx, store.Item{PK: pkBrowsers, SK: skBrowsersEnded, Doc: doc, TTL: now.Add(time.Hour).Unix()}, store.Cond{})
}

// freshWorkerLeft is how long until the fresh task after planque's last
// hosted end should take a session, or 0 when that end isn't within
// browserFreshWorker (or isn't known).
func (s *Server) freshWorkerLeft(ctx context.Context) time.Duration {
	it, found, err := s.KV.Get(ctx, pkBrowsers, skBrowsersEnded)
	if err != nil || !found {
		return 0
	}
	var rec browserEndedRecord
	if json.Unmarshal(it.Doc, &rec) != nil || rec.At <= 0 {
		return 0
	}
	left := time.UnixMilli(rec.At).Add(browserFreshWorker).Sub(s.now())
	if left <= 0 || left > browserFreshWorker {
		return 0
	}
	return left
}

// callBeganKey keeps when a taf's call began on its context: a start's wait
// for the worker ends while the call can still answer inside KIFF's forward
// timeout, whatever the account's lease already took.
type callBeganKey struct{}

func withCallBegan(ctx context.Context, at time.Time) context.Context {
	return context.WithValue(ctx, callBeganKey{}, at)
}

// startWhenReady starts a session on w, waiting within the call for a task
// to take it (see above). A start still not taken comes back as a
// SettlingError when the worker said it's settling, or when planque's own
// last hosted end is recent; otherwise as the worker's own error.
func (s *Server) startWhenReady(ctx context.Context, w browser.Worker, start browser.Start) (browser.Session, error) {
	end := time.Now().Add(browserSettleWait)
	if d, ok := ctx.Deadline(); ok && d.Add(-browserRunNeeds).Before(end) {
		end = d.Add(-browserRunNeeds)
	}
	if began, ok := ctx.Value(callBeganKey{}).(time.Time); ok {
		if last := began.Add(kiffForwardTimeout - browserCallRoom); last.Before(end) {
			end = last
		}
	}
	asked := false
	for {
		sess, err := w.Start(ctx, start)
		if err == nil || !browser.NotReady(err) {
			return sess, err
		}
		// No task free: this session waits, so one more is asked for, once.
		if !asked {
			asked = true
			s.askTasks(ctx, 1)
		}
		wait := browserSettlePoll
		var se *browser.SettlingError
		if errors.As(err, &se) {
			wait = max(wait, time.Duration(se.RetryAfter)*time.Second)
		}
		if time.Now().Add(wait).After(end) {
			return nil, s.notReadyYet(ctx, err)
		}
		select {
		case <-ctx.Done():
			return nil, s.notReadyYet(ctx, err)
		case <-time.After(wait):
		}
	}
}

// notReadyYet is a start no task took after the wait: the worker's settling,
// a recent end's fresh task, or the worker's own error.
func (s *Server) notReadyYet(ctx context.Context, err error) error {
	var se *browser.SettlingError
	if errors.As(err, &se) {
		return se
	}
	if left := s.freshWorkerLeft(context.WithoutCancel(ctx)); left > 0 {
		return &browser.SettlingError{RetryAfter: int((left + time.Second - 1) / time.Second)}
	}
	return err
}

// settlingRefusal is the answer to a start the worker wasn't ready for:
// nothing was sent, and the browser is getting ready. It's browser_busy, so
// the taf's own busy retry calls again, with reason settling for the words.
func settlingRefusal(se *browser.SettlingError) map[string]any {
	r := browserRefusal(browser.CodeBrowserBusy, "waiting for the browser: a fresh one is getting ready after the last session, and nothing was sent; try again in about "+strconv.Itoa(se.RetryAfter)+" seconds", false)
	sc := r["structuredContent"].(map[string]any)
	sc["retry_after"] = se.RetryAfter
	sc["reason"] = browser.ReasonSettling
	return r
}
