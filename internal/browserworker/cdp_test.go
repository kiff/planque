package browserworker

import (
	"context"
	"testing"
	"time"
)

// A wait that starts once the oldest events have been dropped still sees
// the next event, and a position from before a drop doesn't return an
// event the wait didn't look for: a session with more than eventsKept
// events still sees a click's navigation begin.
func TestAWaitHoldsAcrossDroppedEvents(t *testing.T) {
	c := &chrome{eventCh: make(chan struct{}, 1), done: make(chan struct{})}
	add := func(method string) {
		c.mu.Lock()
		c.keep(cdpMessage{Method: method, SessionID: "s"})
		c.mu.Unlock()
	}
	for range eventsKept + 30 {
		add("Network.dataReceived")
	}
	from := c.eventsSeen()
	if from != eventsKept+30 {
		t.Fatalf("eventsSeen = %d, want every event sent (%d)", from, eventsKept+30)
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		add("Page.frameStartedNavigating")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, next, err := c.waitEvent(ctx, "s", "Page.frameStartedNavigating", from)
	if err != nil {
		t.Fatalf("the event after %d kept ones wasn't seen: %v", eventsKept, err)
	}
	if next != from+1 {
		t.Fatalf("next = %d, want %d", next, from+1)
	}

	// A position from before the drop starts at the oldest event kept.
	for range eventsKept {
		add("Network.dataReceived")
	}
	short, cancelShort := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelShort()
	if _, _, err := c.waitEvent(short, "s", "Page.frameStartedNavigating", next); err == nil {
		t.Fatal("an event already past was returned again")
	}
	if _, _, err := c.waitEvent(ctx, "s", "Network.dataReceived", 0); err != nil {
		t.Fatalf("a position before the drop: %v", err)
	}
}
