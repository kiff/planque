package browserworker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// A resting session (browser.Rester): kept with its page as it was, while
// its site belongs to whoever takes it next. Nothing the page does by itself
// (a reload, a poll, a line it keeps open) reaches a site:
//   - its proxies refuse every connection, the worker's own robots.txt read
//     included, and end the ones that are open (Proxy.Shut);
//   - a request to its site that a frame pauses is aborted, which leaves the
//     page where it is (an aborted navigation shows no error page), and takes
//     no slot of the site's spacing.
//
// A held send is a request paused in the browser, so it stays held.

// restTurn counts a session's rests and wakes: odd, it rests. A request that
// began in one turn never goes on in another: it waited for a spacing that
// other sessions have moved since.
type restTurn struct{ n atomic.Int64 }

// turn is one of them.
type turn int64

func (t turn) resting() bool { return t%2 == 1 }

func (t *restTurn) now() turn     { return turn(t.n.Load()) }
func (t *restTurn) resting() bool { return t.now().resting() }

// Rest shuts the session's network and answers its state and the worker's
// pace after it.
func (s *session) Rest(ctx context.Context, until time.Time) ([]byte, browser.Pace, error) {
	if s.closed {
		return nil, nil, errors.New("the session is closed")
	}
	if err := s.Keep(ctx, until); err != nil {
		return nil, nil, err
	}
	if !s.rest.resting() {
		s.rest.n.Add(1)
	}
	s.shutNetwork(true)
	// Read last: a page that took its slot before the rest is in it, and none
	// takes one after.
	raw, err := s.readState(ctx)
	return raw, s.owner.PaceNow(), err
}

// Wake takes the pace handed since, and opens the network again.
func (s *session) Wake(ctx context.Context, until time.Time, pace browser.Pace) error {
	if s.closed {
		return errors.New("the session is closed")
	}
	if err := s.Keep(ctx, until); err != nil {
		return err
	}
	if err := s.owner.seedPace(ctx, pace); err != nil {
		return err
	}
	s.shutNetwork(false)
	if s.rest.resting() {
		s.rest.n.Add(1)
	}
	return nil
}

func (s *session) shutNetwork(on bool) {
	s.proxy.Shut(on)
	if s.fetch != nil {
		s.fetch.proxy.Shut(on)
	}
}

// abortAtRest ends a paused request of a resting session, or of a turn that
// ended while it waited.
func (s *session) abortAtRest(sid, request string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.blocked.Add(1)
	_ = s.c.call(ctx, sid, "Fetch.failRequest", map[string]any{"requestId": request, "errorReason": "Aborted"}, nil)
}

// rest and wake are the worker's API for them.
//
//	POST /sessions/{id}/rest {seconds}       → {state, pace}
//	POST /sessions/{id}/wake {seconds, pace} → {}
func (s *Server) rest(w http.ResponseWriter, r *http.Request) {
	s.turn(w, r, func(ctx context.Context, sess browser.Rester, until time.Time, _ browser.Pace) (any, error) {
		raw, pace, err := sess.Rest(ctx, until)
		return map[string]any{"state": json.RawMessage(raw), "pace": pace}, err
	})
}

func (s *Server) wake(w http.ResponseWriter, r *http.Request) {
	s.turn(w, r, func(ctx context.Context, sess browser.Rester, until time.Time, pace browser.Pace) (any, error) {
		return struct{}{}, sess.Wake(ctx, until, pace)
	})
}

func (s *Server) turn(w http.ResponseWriter, r *http.Request, do func(context.Context, browser.Rester, time.Time, browser.Pace) (any, error)) {
	var in struct {
		Seconds int          `json:"seconds"`
		Pace    browser.Pace `json:"pace,omitempty"`
	}
	if err := decode(r, &in); err != nil || in.Seconds < 1 {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	h, ok := s.take(w, r)
	if !ok {
		return
	}
	defer s.release(h)
	sess, ok := h.sess.(browser.Rester)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "this session doesn't rest")
		return
	}
	out, err := do(r.Context(), sess, time.Now().Add(time.Duration(in.Seconds)*time.Second), in.Pace)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}
