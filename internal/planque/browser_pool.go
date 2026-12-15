package planque

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/browserpool"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// The pool (docs/browser-scale-out.md, sections 2 and 8). With a setter
// (Server.BrowserSetter, PLANQUE_BROWSER_SETTER), each hosted session is
// one record in the pool (internal/browserpool), and planque asks the setter
// for running + waiting + spare tasks on each session's start and close.
// planque never calls ECS: the setter clamps every count to its own maximum
// and sends nothing but the count. Without a setter, nothing is written or
// asked, and the worker service keeps the fixed count the deploy gave it.

// Invoker invokes the setter (awsapi.Invoker).
type Invoker interface {
	Invoke(ctx context.Context, payload []byte) ([]byte, error)
}

var (
	// poolLowerEvery is the least time between two asks that lower the
	// count: a rise is asked at once, since a session may be waiting for it.
	poolLowerEvery = 30 * time.Second
	// poolAskTimeout bounds each ask, so a setter that doesn't answer
	// delays a session's start or close by no more than this.
	poolAskTimeout = 2 * time.Second
)

// poolSetSK is the record of the last count asked.
const poolSetSK = "SET"

// poolSet is the last count planque asked for, and when.
type poolSet struct {
	Count int   `json:"count"`
	At    int64 `json:"at"`
}

// poolRun keeps a session's record in the pool until until.
func (s *Server) poolRun(ctx context.Context, l *browserLease, until time.Time) {
	if s.BrowserSetter == nil || l == nil {
		return
	}
	run := rand.Text()
	it := store.Item{PK: browserpool.PK, SK: browserpool.SK(run), Doc: []byte("{}"), Ver: 1, Lease: until.UnixMilli(), TTL: until.Add(time.Hour).Unix()}
	if err := s.KV.Put(ctx, it, store.Cond{NotExists: true}); err != nil {
		s.log().WarnContext(ctx, "browser pool: a session's record wasn't kept", logerr.Attr("error", err))
		return
	}
	l.Run, l.RunUntil = run, until.UnixMilli()
	s.askPool(ctx)
}

// poolStarted records the task the session started on and asks the setter
// to protect it from scale-in. A session whose task isn't protected keeps
// the count from being lowered (askPool), so scale-in can't stop it.
func (s *Server) poolStarted(ctx context.Context, l *browserLease, sess browser.Session) {
	if s.BrowserSetter == nil || l == nil || l.Run == "" || sess == nil {
		return
	}
	addr, _, ok := strings.Cut(sess.ID(), "/")
	if !ok || addr == "" {
		// One task at the worker's own address: there's no scale-in to keep
		// it from.
		return
	}
	doc, _ := json.Marshal(browserpool.Run{Addr: addr})
	if err := s.KV.Put(ctx, store.Item{PK: browserpool.PK, SK: browserpool.SK(l.Run), Doc: doc, Ver: 2,
		Lease: l.RunUntil, TTL: time.UnixMilli(l.RunUntil).Add(time.Hour).Unix()}, store.Cond{Ver: ptr(int64(1))}); err != nil {
		s.log().WarnContext(ctx, "browser pool: a session's task wasn't kept", logerr.Attr("error", err))
		return
	}
	payload, _ := json.Marshal(browserpool.Ask{Protect: l.Run})
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), poolAskTimeout)
	defer cancel()
	if _, err := s.BrowserSetter.Invoke(ctx, payload); err != nil {
		s.log().WarnContext(ctx, "browser pool: the session's task wasn't protected", logerr.Attr("error", err))
		return
	}
	doc, _ = json.Marshal(poolRunDoc{Run: browserpool.Run{Addr: addr}, Protected: true})
	_ = s.KV.Put(ctx, store.Item{PK: browserpool.PK, SK: browserpool.SK(l.Run), Doc: doc, Ver: 3,
		Lease: l.RunUntil, TTL: time.UnixMilli(l.RunUntil).Add(time.Hour).Unix()}, store.Cond{Ver: ptr(int64(2))})
}

// poolRunDoc is a run's record as planque keeps it: the setter reads only
// its address (browserpool.Run).
type poolRunDoc struct {
	browserpool.Run
	Protected bool `json:"protected,omitempty"`
}

// poolDone takes the session's record out of the pool and asks again.
func (s *Server) poolDone(ctx context.Context, l *browserLease) {
	if s.BrowserSetter == nil || l == nil || l.Run == "" {
		return
	}
	if _, _, err := s.KV.Delete(ctx, browserpool.PK, browserpool.SK(l.Run)); err != nil {
		s.log().WarnContext(ctx, "browser pool: a session's record wasn't taken out", logerr.Attr("error", err))
	}
	l.Run = ""
	s.askPool(ctx)
}

// askPool asks the setter for running + waiting + spare tasks, waiting being
// the line's checked places (browser_line.go). A rise is asked at
// once; a fall at most every poolLowerEvery, and never while a running
// session's task isn't protected, a session still starting included, since
// lowering the count could then stop it.
func (s *Server) askPool(ctx context.Context) {
	if s.BrowserSetter == nil {
		return
	}
	now := s.now()
	items, err := s.KV.Query(ctx, browserpool.PK, browserpool.SK(""))
	if err != nil {
		s.log().WarnContext(ctx, "browser pool: the pool wasn't read", logerr.Attr("error", err))
		return
	}
	running, unprotected := 0, 0
	for _, it := range items {
		if it.Lease <= now.UnixMilli() {
			continue
		}
		running++
		var d poolRunDoc
		// A session not yet started has no task protected either: it may be
		// starting on a task scale-in could stop.
		if json.Unmarshal(it.Doc, &d) != nil || !d.Protected {
			unprotected++
		}
	}
	want := browserpool.Desired(running, s.lineWaiting(ctx, now))
	last, found, err := s.KV.Get(ctx, browserpool.PK, poolSetSK)
	if err != nil {
		return
	}
	var set poolSet
	if found {
		_ = json.Unmarshal(last.Doc, &set)
		if want == set.Count {
			return
		}
		if want < set.Count && (unprotected > 0 || now.Sub(time.UnixMilli(set.At)) < poolLowerEvery) {
			return
		}
	}
	payload, _ := json.Marshal(browserpool.Ask{Count: &want})
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), poolAskTimeout)
	defer cancel()
	if _, err := s.BrowserSetter.Invoke(actx, payload); err != nil {
		s.log().WarnContext(ctx, "browser pool: the setter wasn't asked", slog.Int("count", want), logerr.Attr("error", err))
		return
	}
	doc, _ := json.Marshal(poolSet{Count: want, At: now.UnixMilli()})
	_ = s.KV.Put(actx, store.Item{PK: browserpool.PK, SK: poolSetSK, Doc: doc, Ver: last.Ver + 1}, store.Cond{})
}

func ptr[T any](v T) *T { return &v }
