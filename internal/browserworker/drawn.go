package browserworker

import (
	"context"
	"encoding/json"
	"time"
)

// A page is read once its script has drawn it. Its document being complete
// isn't that: a page of rates, prices or scores asks for its figures once it
// has loaded, and what a click sets off asks later still. So every act that
// reads the page (Open, ReadPage, Do, View, a held send's release) waits as
// ready does. Three don't. The health check runs no script of the page's.
// The owner's own input (Input) is followed by their own eyes. And Look, the
// read a kept yes is held to, answers at once or not at all: its caller sends
// nothing unless the page is as it was shown.

// pageQuiet is how long a page has nothing on its way before it's read, at
// most pageQuietMost after its document was complete. quietRoom is what's
// left of a call for the read itself.
const (
	pageQuiet     = 400 * time.Millisecond
	pageQuietMost = 3 * time.Second
	quietRoom     = 2 * time.Second
)

// ready waits for the page's document to be complete, and then until its
// script has nothing on its way. A page that never goes quiet is read at the
// limit.
func (s *session) ready(ctx context.Context) error {
	if err := s.settle(ctx); err != nil {
		return err
	}
	s.c.quiet(ctx, pageQuiet, pageQuietMost)
	return nil
}

// asks is what a browser's pages have asked for: the requests whose answers
// can still change what a page says, and when it last asked or was answered.
// It's kept as the events come in, in their order (keep), since the handlers
// run in none.
type asks struct {
	open map[string]time.Time // session and request, and when it was asked
	last time.Time
}

// draws says whether a request of this kind (CDP's Network.ResourceType) can
// change what the page says once it's answered. A stream or a socket stays
// open by design, and an image, a style or a beacon changes no words.
func draws(kind string) bool {
	switch kind {
	case "Document", "Script", "XHR", "Fetch":
		return true
	}
	return false
}

// follow keeps asks with an event. c.mu is held.
func (c *chrome) follow(m cdpMessage) {
	switch m.Method {
	case "Fetch.requestPaused":
		// Any kind, and a frame's too, whose network the worker isn't told of.
		c.asks.last = time.Now()
	case "Network.requestWillBeSent", "Network.loadingFinished", "Network.loadingFailed":
		var p struct {
			RequestID string `json:"requestId"`
			Type      string `json:"type"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.RequestID == "" {
			return
		}
		key := m.SessionID + " " + p.RequestID
		if m.Method != "Network.requestWillBeSent" {
			if _, ok := c.asks.open[key]; ok {
				delete(c.asks.open, key)
				c.asks.last = time.Now()
			}
			return
		}
		if draws(p.Type) {
			if c.asks.open == nil {
				c.asks.open = map[string]time.Time{}
			}
			c.asks.open[key] = time.Now()
			c.asks.last = time.Now()
		}
	case "Page.frameNavigated":
		// A new page of the tab's: what the last one still waited for changes
		// nothing on this one.
		var p struct {
			Frame struct {
				ParentID string `json:"parentId"`
			} `json:"frame"`
		}
		if json.Unmarshal(m.Params, &p) == nil && p.Frame.ParentID == "" {
			clear(c.asks.open)
		}
	}
}

// waits says whether a request is one the page waits for: not while it's kept
// for the person (hold.go), or the page would be kept from being read for as
// long as they take, and again once they said yes.
func (c *chrome) waits(session, request string, on bool) {
	if request == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !on {
		delete(c.asks.open, session+" "+request)
		return
	}
	if c.asks.open == nil {
		c.asks.open = map[string]time.Time{}
	}
	c.asks.open[session+" "+request] = time.Now()
}

// waiting says whether a page still waits for an answer that has been on its
// way for longer than a page has to be still: what's read now may not be
// whole. One that only asks again and again, and is answered, isn't waiting.
func (c *chrome) waiting() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, asked := range c.asks.open {
		if time.Since(asked) >= pageQuiet {
			return true
		}
	}
	return false
}

// quiet waits until the pages have had nothing on its way for still: for at
// most most, and leaving ctx quietRoom for what comes after.
func (c *chrome) quiet(ctx context.Context, still, most time.Duration) {
	end := time.Now().Add(most)
	if d, ok := ctx.Deadline(); ok && d.Add(-quietRoom).Before(end) {
		end = d.Add(-quietRoom)
	}
	for {
		c.mu.Lock()
		left := still
		if len(c.asks.open) == 0 {
			left = still - time.Since(c.asks.last)
		}
		c.mu.Unlock()
		if left <= 0 || !time.Now().Before(end) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case <-time.After(min(left, time.Until(end), 50*time.Millisecond)):
		}
	}
}
