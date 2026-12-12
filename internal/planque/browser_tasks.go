package planque

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/browserscale"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// The hosted browser's task count (docs/browser-scale-out.md §2). Each
// worker task runs one session, so the tasks needed are exactly planque's
// sessions: running, plus waiting, plus a spare. planque keeps a record per
// task that runs one (browserscale.PK, by the task's address), counts them,
// and asks the setter for that many; the setter clamps it to its own
// minimum and maximum, and protects a busy task from scale-in only while
// its record is live. planque never calls ECS.

// browserScaler is the task setter as planque calls it.
type browserScaler interface {
	Count(ctx context.Context, n int) (int, error)
	Protect(ctx context.Context, addr string) error
}

// browserSpare is the tasks kept ready past what's running and waiting,
// so the next session starts on a warm task.
const browserSpare = 1

// browserCountEvery is how often the count may go down: a raise goes at
// once, since a session waits for it.
const browserCountEvery = 5 * time.Second

// taskCount is the last count planque asked for, and when.
type taskCount struct {
	mu    sync.Mutex
	at    time.Time
	asked int
}

// runningTasks counts the task records whose session's lease is live.
func (s *Server) runningTasks(ctx context.Context) (int, error) {
	items, err := s.KV.Query(ctx, browserscale.PK, "")
	if err != nil {
		return 0, err
	}
	now := s.now().UnixMilli()
	n := 0
	for _, it := range items {
		if it.Lease > now {
			n++
		}
	}
	return n, nil
}

// askTasks asks the setter for the running sessions, plus waiting, plus the
// spare: never fewer than run now. A lower count goes at most every
// browserCountEvery; a higher one at once.
func (s *Server) askTasks(ctx context.Context, waiting int) {
	if s.BrowserScaler == nil {
		return
	}
	running, err := s.runningTasks(ctx)
	if err != nil {
		s.log().WarnContext(ctx, "the browser's tasks couldn't be counted", logerr.Err(err))
		return
	}
	want := running + waiting + browserSpare
	now := s.now()
	t := &s.browserTasks
	t.mu.Lock()
	if !t.at.IsZero() && (want == t.asked || (want < t.asked && now.Sub(t.at) < browserCountEvery)) {
		t.mu.Unlock()
		return
	}
	t.at, t.asked = now, want
	t.mu.Unlock()
	if _, err := s.BrowserScaler.Count(ctx, want); err != nil {
		s.log().WarnContext(ctx, "the browser's task count wasn't set", logerr.Err(err))
		// Asked again next time, whatever it is.
		t.mu.Lock()
		t.at = time.Time{}
		t.mu.Unlock()
	}
}

// taskTaken records that sess, under l, runs on its worker task, until l
// ends, and asks the setter to protect that task and to count again.
func (s *Server) taskTaken(ctx context.Context, sess browser.Session, l *browserLease) {
	if s.BrowserScaler == nil || l == nil {
		return
	}
	tasked, ok := sess.(browser.Tasked)
	if !ok || tasked.Task() == "" {
		return
	}
	holder := ""
	if l.Sites != nil {
		holder = l.Sites.Holder
	} else {
		var id [12]byte
		if _, err := rand.Read(id[:]); err != nil {
			return
		}
		holder = hex.EncodeToString(id[:])
	}
	l.Task = tasked.Task()
	if err := s.putTaskRecord(ctx, l.Task, holder, l.Until); err != nil {
		s.log().WarnContext(ctx, "the browser's task record wasn't kept", logerr.Err(err))
		l.Task = ""
		return
	}
	s.protectTask(ctx, l.Task)
	s.askTasks(ctx, 0)
}

// taskHeld moves l's task record to l's new end, and protects its task
// for it again.
func (s *Server) taskHeld(ctx context.Context, l *browserLease) {
	if s.BrowserScaler == nil || l == nil || l.Task == "" {
		return
	}
	it, found, err := s.KV.Get(ctx, browserscale.PK, l.Task)
	var rec browserscale.Record
	if err != nil || !found || json.Unmarshal(it.Doc, &rec) != nil {
		return
	}
	if err := s.putTaskRecord(ctx, l.Task, rec.Holder, l.Until); err == nil {
		s.protectTask(ctx, l.Task)
	}
}

// taskFreed frees l's task record once its session closed, and counts
// again: the task ends with its session, and the service starts a fresh one.
func (s *Server) taskFreed(ctx context.Context, l *browserLease) {
	if s.BrowserScaler == nil || l == nil || l.Task == "" {
		return
	}
	if _, _, err := s.KV.Delete(ctx, browserscale.PK, l.Task); err != nil {
		s.log().WarnContext(ctx, "the browser's task record wasn't freed: it lapses with its lease", logerr.Err(err))
	}
	l.Task = ""
	s.askTasks(ctx, 0)
}

func (s *Server) putTaskRecord(ctx context.Context, addr, holder string, until int64) error {
	if until <= s.now().UnixMilli() {
		return errors.New("the session's lease has ended")
	}
	doc, err := json.Marshal(browserscale.Record{Holder: holder})
	if err != nil {
		return err
	}
	// A task runs one session: a record left by the one before it, past its
	// lease or not, is that task's no longer.
	return s.KV.Put(ctx, store.Item{PK: browserscale.PK, SK: addr, Doc: doc, Lease: until, TTL: time.UnixMilli(until).Add(time.Hour).Unix()}, store.Cond{})
}

func (s *Server) protectTask(ctx context.Context, addr string) {
	if err := s.BrowserScaler.Protect(ctx, addr); err != nil {
		why := protectWhy(err)
		s.log().WarnContext(ctx, "the browser's task wasn't protected from scale-in", logerr.Err(err), slog.String("why", why))
	}
}

func protectWhy(err error) string {
	if errors.Is(err, browserscale.ErrNoSession) {
		return "no_live_record"
	}
	return "setter"
}
