package planque

import (
	"context"
	"errors"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// A kept browser gives its site back at each call's end.
//
// A session outlives its call twice: a run's, for the run's next call
// (browser_run.go), and one whose send waits for its person (send_hand.go).
// While it waits it does nothing on its site, so it doesn't keep the site
// from anybody: it rests (browser.Rester). Its network is shut, its page's
// last visits go into their hosts' slots, and its sites' leases are freed.
// Whoever goes on with it takes the sites again first, as any session does,
// with the slots as they are by then, and only then is its network opened.
//
// What stays shut: nothing leaves a resting session, its record names its
// one grant, and a slot says a host and a time, never whose. A page is one
// taf's: another's call starts a session of its own.
//
// What keeps a site through its whole step, as ever: a call at work, a
// payment (browsePay), and the person's own hand-over and sign-in view.

// rests says the hosted worker rests a session between two calls. With one
// that can't, a kept session keeps its sites, as before.
func (s *Server) rests(ctx context.Context) bool {
	if _, reads := s.Browser.(contractReader); !reads {
		return true
	}
	state, n := s.workerState(ctx)
	return state == workerCurrent && n >= browser.RestContract
}

// restSession gives a kept session's sites back until its next call: it
// answers whether the session rests, and its state as a close answers it.
// sent is each host planque sent it to since it took its sites. After an
// error the session may be cut from its sites with its pace untold: its
// caller ends it.
func (s *Server) restSession(ctx context.Context, sess browser.Session, l *browserLease, sent browser.Pace, until time.Time) ([]byte, bool, error) {
	if l.Rests != nil {
		return nil, true, nil
	}
	if !s.rests(ctx) {
		return nil, false, nil
	}
	r, ok := sess.(browser.Rester)
	if !ok {
		return nil, false, nil
	}
	state, pace, err := r.Rest(ctx, until)
	if err != nil {
		return nil, false, err
	}
	l.Rests = &paceReach{}
	if l.Sites != nil {
		*l.Rests = l.Sites.Reach
		s.keepPace(ctx, l.Sites, pace, sent)
		l.Sites = nil
	}
	return state, true, nil
}

// retakeSites takes a resting session's sites again, until until, with their
// slots as they are now, or answers errBrowserBusy with how long another
// session keeps one. The session rests on: wakeSession opens it. One that
// held no sites (the warm browser off) takes none.
func (s *Server) retakeSites(ctx context.Context, l *browserLease, until time.Time) (time.Duration, error) {
	if l.Rests == nil || len(l.Rests.Sites) == 0 {
		return 0, nil
	}
	sl, left, err := s.takeSiteLeases(ctx, l.Rests.Sites, until)
	if err != nil {
		return left, err
	}
	sl.Reach = *l.Rests
	sl.Pace = livePace(s.readPace(ctx, sl.Reach), time.Now())
	l.Sites = sl
	return 0, nil
}

// wakeSession opens a resting session's network, with its sites taken again
// (retakeSites), and keeps it until until. After an error it may be open:
// its sites are held as a started session's are, and its caller ends it.
func (s *Server) wakeSession(ctx context.Context, sess browser.Session, l *browserLease, until time.Time) error {
	if l.Rests == nil {
		return nil
	}
	r, ok := sess.(browser.Rester)
	if !ok {
		return errors.New("the worker wakes no session")
	}
	l.Rests = nil
	if l.Sites == nil {
		return r.Wake(ctx, until, nil)
	}
	l.Sites.Started = true
	return r.Wake(ctx, until, l.Sites.Pace)
}

// untilFree asks take until it isn't answered busy, or until end: once when
// end isn't ahead. It answers the wait left when it stays busy.
func (s *Server) untilFree(ctx context.Context, end time.Time, take func() (time.Duration, error)) (time.Duration, error) {
	left, err := take()
	for errors.Is(err, errBrowserBusy) && s.now().Before(end) {
		select {
		case <-ctx.Done():
			return left, err
		case <-time.After(min(browserLeasePoll, max(end.Sub(s.now()), time.Millisecond))):
		}
		left, err = take()
	}
	return left, err
}
