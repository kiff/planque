package browserworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// Two tasks keep a site's spacing between them through the pace handed on:
// a page on one task, its pace handed to the other's session, and that
// session's page on the site waits the crawl-delay out. The same session
// started without the pace doesn't wait: the pace is what holds it.
func TestTheSpacingHoldsAcrossTasksThroughThePace(t *testing.T) {
	one, _ := agentWorker(t)
	two, _ := agentWorker(t)
	three, _ := agentWorker(t)
	for _, w := range []*Local{one, two, three} {
		w.NavigateWait = 3 * time.Second
	}
	ctx := context.Background()
	slow := agentShop(t, "User-agent: KIFF-agent\nCrawl-delay: 5\n")
	open := func(w *Local, pace browser.Pace, path string) error {
		st := startFor(slow.Server)
		st.Pace = pace
		sess, err := w.Start(ctx, st)
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close(ctx)
		_, err = sess.Open(ctx, slow.URL+path)
		return err
	}
	if err := open(one, nil, "/item/pen"); err != nil {
		t.Fatal(err)
	}
	pace := one.PaceNow()
	if len(pace) != 1 {
		t.Fatalf("the first task's pace: %v", pace)
	}
	var paced *browser.PacedError
	if err := open(two, pace, "/cart"); !errors.As(err, &paced) || paced.RetryAfter < 3 || paced.RetryAfter > 5 {
		t.Fatalf("the second task, handed the pace, inside the crawl-delay: %v, want a pause of about 5 s", err)
	}
	if err := open(three, nil, "/cart"); err != nil {
		t.Fatalf("a task with no pace handed: %v", err)
	}
}

// A handed pace is taken as the later of it and the worker's own for each
// host; a time long past any spacing is left out, one far ahead is taken
// as the longest spacing ahead, and a pace too big to be one is ignored.
func TestAHandedPaceIsCheckedBeforeItsTaken(t *testing.T) {
	l := &Local{}
	ctx := context.Background()
	now := time.Now()
	mine := now.Add(-time.Second)
	l.paceEntry("mine.example").last = mine
	if err := l.seedPace(ctx, browser.Pace{
		"mine.example":  now.Add(-time.Minute).UnixMilli(),
		"new.example":   now.Add(-2 * time.Second).UnixMilli(),
		"old.example":   now.Add(-2 * robotsKept).UnixMilli(),
		"ahead.example": now.Add(time.Hour).UnixMilli(),
		strings.Repeat("h", browser.PaceHostMax+1): now.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	got := l.PaceNow()
	if got["mine.example"] != mine.UnixMilli() {
		t.Errorf("an older handed time replaced the worker's own: %v", got)
	}
	if got["new.example"] != now.Add(-2*time.Second).UnixMilli() {
		t.Errorf("a new host's time: %v", got)
	}
	if _, ok := got["old.example"]; ok {
		t.Errorf("a time past any spacing was taken: %v", got)
	}
	// Nor is it kept in memory: a handed pace can't grow the worker's.
	l.paceMu.Lock()
	_, oldKept := l.pace["old.example"]
	_, longKept := l.pace[strings.Repeat("h", browser.PaceHostMax+1)]
	l.paceMu.Unlock()
	if oldKept || longKept {
		t.Errorf("a host left out was kept in the worker's memory: old %v, long name %v", oldKept, longKept)
	}
	if a := time.UnixMilli(got["ahead.example"]); a.After(time.Now().Add(paceAhead)) || a.Before(now.Add(paceAhead-time.Second)) {
		t.Errorf("a time an hour ahead: %v", a)
	}
	if len(got) != 3 {
		t.Errorf("a host name over the limit was taken: %v", got)
	}
	big := browser.Pace{}
	for i := range browser.PaceHosts + 1 {
		big["h"+strconv.Itoa(i)+".example"] = now.UnixMilli()
	}
	fresh := &Local{}
	if err := fresh.seedPace(ctx, big); err != nil || len(fresh.PaceNow()) != 0 {
		t.Errorf("a pace over %d hosts was taken: %d", browser.PaceHosts, len(fresh.PaceNow()))
	}
}

// pacedLocal is a worker that records each start's pace and gives a pace.
type pacedLocal struct {
	started []browser.Pace
	pace    browser.Pace
}

func (p *pacedLocal) Start(_ context.Context, st browser.Start) (browser.Session, error) {
	p.started = append(p.started, st.Pace)
	return pacedSess{}, nil
}
func (p *pacedLocal) PaceNow() browser.Pace { return p.pace }

type pacedSess struct{ browser.Session }

func (pacedSess) Close(context.Context) ([]byte, error) { return []byte("{}"), nil }

// Over the API: a start's pace reaches the worker, the close answers the
// worker's pace, and a task that served its one session refuses a second
// start as busy, pace or no pace: one session per task's life stays, so
// two tasks never mean one task serving twice.
func TestThePaceGoesInAtStartAndOutAtCloseOfTheOneSession(t *testing.T) {
	sum := sha256.Sum256([]byte("worker-key"))
	local := &pacedLocal{pace: browser.Pace{"shop.example": 1700000000000}}
	srv := &Server{Local: local, KeySHA256: hex.EncodeToString(sum[:]), Idle: time.Minute, OneSession: true}
	api := httptest.NewServer(srv.Handler())
	t.Cleanup(api.Close)
	c := &browser.Client{URL: api.URL, Key: "worker-key"}
	ctx := context.Background()
	sess, err := c.Start(ctx, browser.Start{Grant: "g", Pace: browser.Pace{"shop.example": 1600000000000}})
	if err != nil {
		t.Fatal(err)
	}
	if len(local.started) != 1 || local.started[0]["shop.example"] != 1600000000000 {
		t.Fatalf("the start's pace at the worker: %v", local.started)
	}
	_, pace, err := sess.(browser.Paced).ClosePace(ctx)
	if err != nil || pace["shop.example"] != 1700000000000 {
		t.Fatalf("the close's pace: %v %v", pace, err)
	}
	if _, err := c.Start(ctx, browser.Start{Grant: "g2", Pace: browser.Pace{"shop.example": 1}}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a second start on a task that served its session: %v", err)
	}
	if len(local.started) != 1 {
		t.Fatalf("the second start reached the browser: %v", local.started)
	}
}
