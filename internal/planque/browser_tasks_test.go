package planque

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/browserscale"
)

// fakeScaler is the task setter as planque sees it: each count asked and
// each task it was asked to protect.
type fakeScaler struct {
	counts    []int
	protected []string
	down      bool
}

func (f *fakeScaler) Count(_ context.Context, n int) (int, error) {
	if f.down {
		return 0, errors.New("setter down")
	}
	f.counts = append(f.counts, n)
	return n, nil
}

func (f *fakeScaler) Protect(_ context.Context, addr string) error {
	f.protected = append(f.protected, addr)
	return nil
}

// taskedWorker starts sessions on the tasks named, one after another, or
// answers that no task is free.
type taskedWorker struct {
	*pacedWorker
	addrs []string
	full  bool
}

type taskedSession struct {
	*pacedSession
	addr string
}

func (s *taskedSession) Task() string { return s.addr }

func (w *taskedWorker) Start(ctx context.Context, st browser.Start) (browser.Session, error) {
	if w.full || len(w.addrs) == 0 {
		return nil, &browser.SettlingError{RetryAfter: 1}
	}
	sess, _ := w.pacedWorker.Start(ctx, st)
	addr := w.addrs[0]
	w.addrs = w.addrs[1:]
	return &taskedSession{pacedSession: sess.(*pacedSession), addr: addr}, nil
}

func taskRecord(t *testing.T, s *Server, addr string) (browserscale.Record, int64, bool) {
	t.Helper()
	it, found, err := s.KV.Get(context.Background(), browserscale.PK, addr)
	if err != nil {
		t.Fatal(err)
	}
	var rec browserscale.Record
	if found {
		_ = json.Unmarshal(it.Doc, &rec)
	}
	return rec, it.Lease, found
}

// Each session a task takes is recorded by the task's address until its
// lease ends, its task protected, and the count asked is the sessions
// running plus a spare. A close frees its record; the lower count waits a
// few seconds, a higher one never does.
func TestEachSessionsTaskIsRecordedProtectedAndCounted(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	w := &taskedWorker{pacedWorker: &pacedWorker{contract: browser.PaceContract}, addrs: []string{"10.0.1.7", "10.0.2.9"}}
	s := warmServer(w, &now)
	f := &fakeScaler{}
	s.BrowserScaler = f
	until := now.Add(time.Minute)

	la := siteSession(t, s, "t_a", []string{"shop.example"}, nil, until)
	a, err := s.startHosted(ctx, w, la, browser.Start{Grant: "g_a", Sites: []string{"shop.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if rec, lease, found := taskRecord(t, s, "10.0.1.7"); !found || lease != until.UnixMilli() || rec.Holder == "" || rec.Holder != la.Sites.Holder || la.Task != "10.0.1.7" {
		t.Fatalf("the first task's record: %+v until %d (%v)", rec, lease, found)
	}
	lb := siteSession(t, s, "t_b", []string{"mail.example"}, nil, until)
	b, err := s.startHosted(ctx, w, lb, browser.Start{Grant: "g_b", Sites: []string{"mail.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.protected, []string{"10.0.1.7", "10.0.2.9"}) || !slices.Equal(f.counts, []int{2, 3}) {
		t.Fatalf("protected %v, counts %v", f.protected, f.counts)
	}

	// A held send keeps its task's record, and its protection, as long as the hold.
	later := now.Add(9 * time.Minute)
	if err := s.holdBrowserLease(ctx, lb, later); err != nil {
		t.Fatal(err)
	}
	if _, lease, _ := taskRecord(t, s, "10.0.2.9"); lease != later.UnixMilli() || len(f.protected) != 3 || f.protected[2] != "10.0.2.9" {
		t.Fatalf("after the hold: until %d, protected %v", lease, f.protected)
	}

	// A close frees the record at once; the count goes down only after the wait.
	if _, err := s.closeHosted(ctx, a, la, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, found := taskRecord(t, s, "10.0.1.7"); found || la.Task != "" {
		t.Fatal("a closed session's task record stayed")
	}
	if !slices.Equal(f.counts, []int{2, 3}) {
		t.Fatalf("lowered within the wait: %v", f.counts)
	}
	now = now.Add(browserCountEvery)
	if _, err := s.closeHosted(ctx, b, lb, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.counts, []int{2, 3, 1}) {
		t.Fatalf("after both closed: %v", f.counts)
	}
	// A lapsed record isn't counted: its session's lease is over.
	_ = s.putTaskRecord(ctx, "10.0.3.3", "h", now.Add(time.Second).UnixMilli())
	now = now.Add(2 * time.Second)
	if n, err := s.runningTasks(ctx); err != nil || n != 0 {
		t.Fatalf("a lapsed record counted: %d %v", n, err)
	}
}

// A session that finds no task free asks for one more: running, plus
// itself, plus the spare.
func TestASessionWaitingForATaskAsksForOne(t *testing.T) {
	now := time.Now()
	w := &taskedWorker{pacedWorker: &pacedWorker{contract: browser.PaceContract}, addrs: []string{"10.0.1.7"}}
	s := warmServer(w, &now)
	f := &fakeScaler{}
	s.BrowserScaler = f
	la := siteSession(t, s, "t_a", []string{"shop.example"}, nil, now.Add(time.Minute))
	if _, err := s.startHosted(context.Background(), w, la, browser.Start{Grant: "g_a", Sites: []string{"shop.example"}}); err != nil {
		t.Fatal(err)
	}
	w.full = true
	lb := siteSession(t, s, "t_b", []string{"mail.example"}, nil, now.Add(time.Minute))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.startHosted(ctx, w, lb, browser.Start{Grant: "g_b", Sites: []string{"mail.example"}}); err == nil {
		t.Fatal("started with no task free")
	}
	if !slices.Equal(f.counts, []int{2, 3}) {
		t.Fatalf("counts %v, want [2 3]", f.counts)
	}
}

// With no setter, or a session whose worker names no task, nothing is
// recorded and nothing asked; a setter down is asked again next time.
func TestNoSetterNoRecordAndASetterDownIsAskedAgain(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	w := &taskedWorker{pacedWorker: &pacedWorker{contract: browser.PaceContract}, addrs: []string{"10.0.1.7", "10.0.2.9"}}
	s := warmServer(w, &now)
	la := siteSession(t, s, "t_a", []string{"shop.example"}, nil, now.Add(time.Minute))
	if _, err := s.startHosted(ctx, w, la, browser.Start{Grant: "g_a", Sites: []string{"shop.example"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, found := taskRecord(t, s, "10.0.1.7"); found || la.Task != "" {
		t.Fatal("a record with no setter")
	}
	f := &fakeScaler{down: true}
	s.BrowserScaler = f
	s.askTasks(ctx, 0)
	f.down = false
	s.askTasks(ctx, 0)
	if !slices.Equal(f.counts, []int{1}) {
		t.Fatalf("after the setter came back: %v", f.counts)
	}
}
