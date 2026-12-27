package browserworker

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// paused is a page request of the tab's main frame, as the pause gives it.
func paused(method, url string) requestPaused {
	var p requestPaused
	p.ResourceType = "Document"
	p.FrameID = "main"
	p.Request.Method = method
	p.Request.URL = url
	return p
}

// Invariant: a GET mark that names its fields holds the request itself to them, on its own, without the read's exact bytes: each name in the query must be one the mark names, sent no more often than its count, and the request must keep the mark's method, origin and path
// Category: authority
// Attack: after the read, a page's formdata listener adds a name or another copy of a marked one, or its submit handler moves the form to another host or switches it to POST, so what leaves isn't what KIFF signed
// Refused: the hold fails the request before it leaves (form_mismatch at the step), whatever the page's script did
func TestAFieldMarkHoldsTheRequestToItsNames(t *testing.T) {
	mark := browser.FormMark{Method: "get", Action: "https://shop.example/find", Enctype: browser.FormURLEncoded, Fields: map[string]int{"q": 1, "colour": 2, "list": 1}}
	for name, c := range map[string]struct {
		method, url string
		goes        bool
	}{
		"what the form sends":               {"GET", "https://shop.example/find?list=weekly&q=blue+tea&colour=red&colour=green", true},
		"fewer names, a box left unticked":  {"GET", "https://shop.example/find?list=weekly&q=blue+tea", true},
		"nothing at all":                    {"GET", "https://shop.example/find", true},
		"a formdata listener adds a name":   {"GET", "https://shop.example/find?list=weekly&q=blue+tea&member=m-1001", false},
		"a second copy past its count":      {"GET", "https://shop.example/find?list=weekly&q=blue+tea&q=unsubscribe", false},
		"a third colour past its count":     {"GET", "https://shop.example/find?colour=red&colour=green&colour=blue", false},
		"a name that only differs in case":  {"GET", "https://shop.example/find?Q=blue", false},
		"a semicolon the form never sends":  {"GET", "https://shop.example/find?q=blue;member=1", false},
		"a submit handler moves the host":   {"GET", "https://elsewhere.example/find?q=blue+tea", false},
		"a submit handler switches to POST": {"POST", "https://shop.example/find", false},
		"a submit handler changes the path": {"GET", "https://shop.example/unsubscribe?q=blue+tea", false},
		"a submit handler changes the port": {"GET", "https://shop.example:8443/find?q=blue+tea", false},
		"an escaped name outside the mark":  {"GET", "https://shop.example/find?q%5B%5D=blue", false},
		"the marked name, escaped as sent":  {"GET", "https://shop.example/find?q=caf%C3%A9", true},
	} {
		var h formHold
		if !h.arm(mark) {
			t.Fatal("the mark didn't arm")
		}
		blocked := h.blocks(paused(c.method, c.url), "main", "")
		went, off, _ := h.end()
		if blocked == c.goes || went != c.goes || off == c.goes {
			t.Errorf("%s: blocked %v, went %v, off %v; want it to go: %v", name, blocked, went, off, c.goes)
		}
	}
	// A mark of method and action alone holds no names: the read's bytes do.
	var h formHold
	h.arm(browser.FormMark{Method: "get", Action: "https://shop.example/find"})
	if h.blocks(paused("GET", "https://shop.example/find?member=m-1001"), "main", "") {
		t.Error("a two-key mark held the query's names")
	}
	// A mark whose fields aren't a mark's arms nothing.
	for _, bad := range []browser.FormMark{
		{Method: "get", Action: "https://shop.example/find", Enctype: browser.FormURLEncoded, Fields: map[string]int{"q": 0}},
		{Method: "get", Action: "https://shop.example/find", Enctype: "text/plain", Fields: map[string]int{"q": 1}},
		{Method: "post", Action: "https://shop.example/find", Enctype: browser.FormURLEncoded, Fields: map[string]int{"q": 1}},
	} {
		var h formHold
		if h.arm(bad) {
			t.Errorf("%+v armed", bad)
		}
	}
}

// A load in a frame that the browser gave no reason for may be a form's.
func TestAFramesLoadWithNoReasonIsHeldWithItsForm(t *testing.T) {
	load := paused("GET", "https://other.example/card")
	load.FrameID = "frame"
	for why, held := range map[string]bool{"": true, "formSubmissionGet": true, "formSubmissionPost": true, "initialFrameNavigation": false, "scriptInitiated": false} {
		var h formHold
		h.arm(browser.FormMark{Host: "https://shop.example"})
		if got := h.blocks(load, "main", why); got != held {
			t.Errorf("%q: held %v, want %v", why, got, held)
		}
	}
}

// A script's send counts under a mark that says its host alone, to that host,
// and only a send does: under a whole one the request it names is the form's.
func TestAScriptsSendCountsForItsHostAlone(t *testing.T) {
	for _, c := range []struct {
		name string
		mark browser.FormMark
		p    requestPaused
		went bool
	}{
		{"to the host", browser.FormMark{Host: "https://shop.example"}, paused("POST", "https://shop.example/order"), true},
		{"to another host", browser.FormMark{Host: "https://shop.example"}, paused("POST", "https://other.example/order"), false},
		{"a look", browser.FormMark{Host: "https://shop.example"}, paused("GET", "https://shop.example/zones"), false},
		{"under a whole mark", browser.FormMark{Method: "post", Action: "https://shop.example/order"}, paused("POST", "https://shop.example/count"), false},
	} {
		var h formHold
		h.arm(c.mark)
		h.sent(c.p)
		if went, _, _ := h.end(); went != c.went {
			t.Errorf("%s: went %v, want %v", c.name, went, c.went)
		}
	}
}

// A load's reason is its own frame's, and the last one said.
func TestAFramesReasonIsItsOwnAndTheLast(t *testing.T) {
	c := &chrome{}
	for _, said := range []string{`{"frameId":"a","reason":"initialFrameNavigation"}`, `{"frameId":"a","reason":"formSubmissionGet"}`, `{"frameId":"b","reason":"scriptInitiated"}`} {
		c.events = append(c.events, cdpMessage{Method: "Page.frameRequestedNavigation", Params: json.RawMessage(said)})
	}
	for frame, want := range map[string]string{"a": "formSubmissionGet", "b": "scriptInitiated", "c": ""} {
		if got := c.frameAsked(frame); got != want {
			t.Errorf("frame %s: %q, want %q", frame, got, want)
		}
	}
}

// Under a mark that says its host alone, any form is held to it until the tab
// itself has gone there; a load that's no form's goes on once something went.
func TestAFormIsHeldUntilItsTabHasGone(t *testing.T) {
	const home, away = "https://shop.example/ship", "https://other.example/pay"
	type load struct{ frame, url, why string }
	for _, c := range []struct {
		name  string
		loads []load
		held  bool // the last load
	}{
		{"a form home in a frame, then the tab goes on", []load{{"f", home, "formSubmissionPost"}, {"main", away, "scriptInitiated"}}, false},
		{"a form home in a frame, then another away", []load{{"f", home, "formSubmissionPost"}, {"main", away, "formSubmissionGet"}}, true},
		{"the page's own frame, then the tab goes on", []load{{"f", home, "initialFrameNavigation"}, {"main", away, "scriptInitiated"}}, true},
		{"the tab home, and its answer sends a form on", []load{{"main", home, "formSubmissionPost"}, {"main", away, "formSubmissionPost"}}, false},
		{"the tab home, and its answer sends one in a frame", []load{{"main", home, "formSubmissionPost"}, {"f", away, "formSubmissionPost"}}, false},
	} {
		var h formHold
		h.arm(browser.FormMark{Host: "https://shop.example"})
		held := false
		for _, l := range c.loads {
			p := paused("GET", l.url)
			p.FrameID = l.frame
			held = h.blocks(p, "main", l.why)
		}
		if held != c.held {
			t.Errorf("%s: held %v, want %v", c.name, held, c.held)
		}
	}
}
