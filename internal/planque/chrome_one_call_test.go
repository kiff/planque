package planque

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// A connection's calls in the owner's Chrome run one at a time: the first
// takes the turn, a second waits for it, and a third, finding one already
// waiting, is refused at once; when the first ends, the second runs.
func TestChromeCallsRunOneAtATimeWithOneWaiting(t *testing.T) {
	e := chromeEnv(t)
	g := &Grant{ID: "grt_one", Tenant: tenant}
	old := chromeQueueWait
	chromeQueueWait = 3 * time.Second
	t.Cleanup(func() { chromeQueueWait = old })
	ctx := context.Background()
	first, _, err := e.s.chromeCallLease(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		l, _, err := e.s.chromeCallLease(ctx, g)
		if err == nil {
			e.s.dropBrowserLease(ctx, l)
		}
		got <- err
	}()
	// The second is waiting: the third is a burst's, refused at once.
	time.Sleep(300 * time.Millisecond)
	began := time.Now()
	if _, left, err := e.s.chromeCallLease(ctx, g); !errors.Is(err, errBrowserBusy) || time.Since(began) > time.Second || left <= 0 {
		t.Fatalf("a third call: %v after %v (left %v), want busy at once", err, time.Since(began), left)
	}
	// Another connection's calls aren't held by this one's.
	other, _, err := e.s.chromeCallLease(ctx, &Grant{ID: "grt_other", Tenant: tenant})
	if err != nil {
		t.Fatalf("another connection: %v", err)
	}
	e.s.dropBrowserLease(ctx, other)
	e.s.dropBrowserLease(ctx, first)
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("the waiting call: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the waiting call didn't take its turn")
	}
	// Free again: a call takes it at once.
	l, _, err := e.s.chromeCallLease(ctx, g)
	if err != nil {
		t.Fatalf("after both: %v", err)
	}
	e.s.dropBrowserLease(ctx, l)
}

// A call that waits longer than chromeQueueWait for its turn is refused,
// with the seconds to wait, and nothing is sent.
func TestAChromeCallWaitsItsTurnOnlySoLong(t *testing.T) {
	e := chromeEnv(t)
	g := &Grant{ID: "grt_slow", Tenant: tenant}
	old := chromeQueueWait
	chromeQueueWait = 400 * time.Millisecond
	t.Cleanup(func() { chromeQueueWait = old })
	ctx := context.Background()
	first, _, err := e.s.chromeCallLease(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	defer e.s.dropBrowserLease(ctx, first)
	began := time.Now()
	_, left, err := e.s.chromeCallLease(ctx, g)
	if !errors.Is(err, errBrowserBusy) || time.Since(began) < 350*time.Millisecond || left <= 0 {
		t.Fatalf("waited %v: %v (left %v)", time.Since(began), err, left)
	}
	r := chromeBusyRefusal(left)
	if sc := r["structuredContent"].(map[string]any); sc["retry_after"] == nil {
		t.Fatalf("refusal: %v", r)
	}
	// Its place in the queue is free again: the next call may wait.
	if _, _, err := e.s.takeOneLease(ctx, tenantPK(tenant), skChromeWait(g.ID), time.Now().Add(time.Second)); err != nil {
		t.Fatalf("the queue's place stayed taken: %v", err)
	}
}

// Through a call: seven opens at once into the owner's Chrome send one step;
// one more waits its turn, and the other five are refused at once
// (browser_busy), so the Chrome never holds a queue of the connection's
// steps.
func TestABurstOfOpensSendsOneStepAtATime(t *testing.T) {
	c := newChromeRig(t)
	g := c.grant(t)
	chromeWaitFor = 700 * time.Millisecond
	c.online(t) // no answer set: the Chrome never answers, so each step waits
	type result struct {
		code string
		took time.Duration
	}
	out := make(chan result, 7)
	began := time.Now()
	for range 7 {
		go func() {
			// Each call has a record of its own, as a request reads it.
			own, err := c.s.loadGrant(context.Background(), tenant, g.ID)
			if err != nil {
				out <- result{err.Error(), 0}
				return
			}
			_, sc := c.call(own, browseOpen, map[string]any{"url": "https://shop.example/"})
			out <- result{code(sc), time.Since(began)}
		}()
	}
	time.Sleep(400 * time.Millisecond)
	opens := 0
	for _, s := range c.sent() {
		if s["op"] == "open" {
			opens++
		}
	}
	if opens != 1 {
		t.Fatalf("%d open steps sent at once, want 1", opens)
	}
	busy, down := 0, 0
	for range 7 {
		r := <-out
		switch r.code {
		case browser.CodeBrowserBusy:
			busy++
			if r.took > 400*time.Millisecond {
				t.Errorf("a burst's call was refused only after %v", r.took)
			}
		case browser.CodeBrowserDown:
			down++
		default:
			t.Errorf("a call answered %q", r.code)
		}
	}
	if busy != 5 || down != 2 {
		t.Fatalf("busy %d, unanswered %d: want 5 refused at once and 2 run one after the other", busy, down)
	}
}
