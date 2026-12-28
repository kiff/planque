package browserworker

import (
	"encoding/base64"
	"net"
	"net/url"
	"strings"
	"sync"

	"github.com/kiff/planque/internal/browser"
)

// The form hold. A click whose step says what its form sends
// (browser.Step.Form, a mark the read gave and Matches found exact) is held
// to that mark twice, beyond the send fence, as the owner's Chrome holds it
// (kiff/tafs docs/chrome.md, "What a form sends"):
//
//   - At the submit itself, in the page: a capture listener on the window
//     reads the submit's own submitter and form (page.js `formMark`), and a
//     submit that would send otherwise (the page's script changed the form
//     after the read) is stopped before anything goes.
//   - At the request, for any mark: the submit event alone isn't proof (a
//     page's own form.submit() fires none, and a page's listener can stop
//     the guard's). So while the act runs, the tab's first page request must
//     be the mark's own method to the mark's exact origin (port included)
//     and path, with any query; one to another path, port or origin, or by
//     another method, is failed before it leaves. Then the hold comes down,
//     so the server's redirect and the page it lands on load as any page
//     does, except that a get mark keeps the tab's pages on exactly the
//     form's host (no other host, none of its subdomains) until the act's
//     page has settled. Until the mark's request has gone, a page load in
//     any frame (a form sent into an iframe) is failed too, so a form can't
//     go where the hold doesn't look. No page request at all fails the act
//     too, and not as unsent: a page that sends the form by its own script
//     sends what its script says, not what the mark says. A dialog mark
//     sends nothing, so every page load, in the tab or a frame, is failed,
//     and it passes only when none was made.
//
// A get mark that names its fields (browser.FormMark Fields) holds the
// request to them too, read from the request itself, not the form: each
// name in its query must be one the mark names, sent no more often than
// its count. A page's formdata listener adding a name or another copy of
// one, as its submit handler rewriting the form's action or method, fails
// the request before it leaves. The read's exact bytes (formfields.go)
// hold it as well; the mark's check stands on its own, so what KIFF signed
// is what the request is held to.
//
// A mark that says its host alone (browser.FormMark HostOnly: a form with an
// address, a password or a card in it) holds the act to that host, by any
// method and path: the tab's first page request must go there, or it's
// failed before it leaves. No page request at all is no fault there: such a
// form is often sent by its page's script, whose own request the send fence
// sees and holds, with the host it goes to. A script's send to the named host
// that the fence let on is the form's own: the page may go on from there to
// where the shop takes payment, and what went is never said as unsent. Until
// the tab itself has gone to that host, any form is held to it, sent in the tab
// or into a frame, before a script's send or after it: which load is a form's
// is what the browser says of it (chrome.frameAsked), so a frame the page opens
// for itself beside the form, a card's fields above all, loads. One the browser
// gave no reason for is a form's.
//
// A post mark's request still meets the send fence after the hold, and is
// held there (held_send), as any form post is, unless its person approved
// it: then the hold says which request it is (yes, own), and that one goes.
type formHold struct {
	mu sync.Mutex
	// st is the hold's state, replaced whole by arm and end (never the
	// mutex with it).
	st formState
}

type formState struct {
	on   bool
	mark browser.FormMark
	// method is the mark's as a request says it (GET or POST); origin and
	// path are its action's, origin as scheme://host:port in lower case.
	method, origin, path, host string
	// seen: the act's first page request came; went: it was the mark's, and
	// the hold let it on; off: a page request the hold doesn't allow was
	// failed; frameOff: a page load in a frame (not the tab's own) was
	// failed before the mark's request went. A mark that says its host alone
	// has went for a script's send to that host too, and for a form sent there
	// in a frame; loaded: the tab went there, so the form's page is gone.
	seen, went, loaded, off, frameOff bool
	// body is the exact query (get) or body (post) the read's form sends
	// with the act's own words (formfields.go); set, the mark's request must
	// carry exactly it.
	body    string
	bodySet bool
	// to is the whole address a post goes to, as the read's form has it.
	to string
	// yes: its person approved what the form sends (formyes.go). own is then
	// the id of the mark's request, for the fence to let on once.
	yes bool
	own string
}

// expect holds the armed act's request to what form sends as well, and to
// its whole address where it posts. yes: its person approved that send.
func (h *formHold) expect(form armedForm, yes bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.st.body, h.st.bodySet, h.st.to, h.st.yes = form.Body, true, form.To, yes
}

// owns says p is the approved form's own request, once: the one that blocks
// matched, and not one its answer sends on.
func (h *formHold) owns(p requestPaused) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.st.own == "" || h.st.own != p.RequestID {
		return false
	}
	h.st.own = ""
	return true
}

// yesWent says the armed act's form was approved and its request went.
func (h *formHold) yesWent() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.st.yes && h.st.went
}

// held tells the hold of a request the fence kept: after an approved form
// went, a page load of the tab's among them leaves the act without its answer.
func (h *formHold) held(p requestPaused, mainFrame string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.st.yes && h.st.went && p.ResourceType == "Document" && p.FrameID == mainFrame {
		h.st.off = true
	}
}

// sends is the request's own query (get) or urlencoded body (post).
func sends(p requestPaused, u *url.URL) (string, bool) {
	if p.Request.Method == "GET" {
		return u.RawQuery, true
	}
	if p.Request.PostData != "" || !p.Request.HasPostData {
		return p.Request.PostData, true
	}
	var b []byte
	for _, e := range p.Request.PostDataEntries {
		part, err := base64.StdEncoding.DecodeString(e.Bytes)
		if err != nil {
			return "", false
		}
		b = append(b, part...)
	}
	return string(b), len(b) > 0
}

// arm holds the act to mark. It answers false, holding nothing, for a mark
// that isn't one: a method other than get, post or dialog, an action or a
// host that isn't an https address with a host, or fields that aren't a mark's
// (browser.FormFields).
func (h *formHold) arm(mark browser.FormMark) bool {
	to := mark.Action
	if mark.HostOnly() {
		to = mark.Host
	}
	u, err := url.Parse(to)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return false
	}
	switch mark.Method {
	case "get", "post", "dialog", "":
	default:
		return false
	}
	if !browser.FormFields(mark) {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.st = formState{on: true, mark: mark, method: strings.ToUpper(mark.Method), origin: formOrigin(u), path: formPath(u), host: formHost(u)}
	return true
}

// end takes the hold down and says what the act's page requests were:
// went, the mark's own request went on; off, a page request of the tab's
// the hold doesn't allow was failed; frameOff, a frame's page load was
// failed before the mark's request went.
func (h *formHold) end() (went, off, frameOff bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	went, off, frameOff = h.st.went, h.st.off, h.st.frameOff
	h.st = formState{}
	return went, off, frameOff
}

// blocks is the hold on a paused request: true for one it fails. Only page
// loads (documents) are held; everything else meets the send fence as
// before. A frame's page load (an iframe's, not the tab's own) is failed
// until the mark's own request has gone, and always under a dialog mark:
// a form sent into a frame never goes, so a step the hold refused sent
// nothing. Once the mark's request went, a frame loads as any does (the
// answer's own iframes). why is what the browser says a frame's load is
// (chrome.frameAsked), which a mark that says its host alone goes by (astray).
func (h *formHold) blocks(p requestPaused, mainFrame, why string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := &h.st
	if !st.on || p.ResourceType != "Document" {
		return false
	}
	if st.mark.HostOnly() {
		return st.astray(p, p.FrameID == mainFrame, why)
	}
	if p.FrameID != mainFrame {
		if st.mark.Method == "dialog" || !st.went {
			st.frameOff = true
			return true
		}
		return false
	}
	u, err := url.Parse(p.Request.URL)
	if err != nil || st.mark.Method == "dialog" {
		st.off = true
		return true
	}
	if !st.seen {
		st.seen = true
		if p.Request.Method == st.method && formOrigin(u) == st.origin && formPath(u) == st.path {
			got, ok := sends(p, u)
			if st.mark.Fields != nil && !withinFields(got, st.mark.Fields) {
				// A name the mark doesn't name, or one sent more often than
				// its count, never leaves.
				st.off = true
				return true
			}
			if st.bodySet && (!ok || got != st.body || st.method == "POST" && p.Request.URL != st.to) {
				// What the page's script added, dropped or rewrote since the
				// read never leaves.
				st.off = true
				return true
			}
			st.went = true
			if st.yes {
				st.own = p.RequestID
			}
			return false
		}
		st.off = true
		return true
	}
	if st.mark.Method == "get" && formHost(u) != st.host {
		st.off = true
		return true
	}
	return false
}

// astray is blocks under a mark that says its host alone.
func (st *formState) astray(p requestPaused, tab bool, why string) bool {
	if st.loaded {
		return false
	}
	u, err := url.Parse(p.Request.URL)
	home := err == nil && formOrigin(u) == st.origin
	form := why == "" || strings.HasPrefix(why, "formSubmission")
	switch {
	case tab && home:
		st.went, st.loaded = true, true
	case !form && (!tab || st.went):
	case home:
		st.went = true
	case tab:
		st.off = true
		return true
	default:
		st.frameOff = true
		return true
	}
	return false
}

// sent tells the hold of a send the fence let on: under a mark that says its
// host alone, one to that host is the form's own, sent by its page's script.
func (h *formHold) sent(p requestPaused) {
	switch p.Request.Method {
	case "GET", "HEAD", "OPTIONS":
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if u, err := url.Parse(p.Request.URL); err == nil && h.st.on && h.st.mark.HostOnly() && formOrigin(u) == h.st.origin {
		h.st.went = true
	}
}

// formOrigin is u's scheme, host and port, in lower case, the port always
// given.
func formOrigin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return strings.ToLower(u.Scheme) + "://" + net.JoinHostPort(formHost(u), port)
}

// formHost is u's host name in lower case, without a trailing dot.
func formHost(u *url.URL) string {
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

// formPath is u's path as sent, "/" for none.
func formPath(u *url.URL) string {
	if p := u.EscapedPath(); p != "" {
		return p
	}
	return "/"
}

// withinFields says a request's query (a get's) or body (a post's) sends only names fields names,
// each no more often than its count. A query that doesn't parse as a form's
// (a semicolon, a bad escape) isn't one.
func withinFields(query string, fields map[string]int) bool {
	got, err := url.ParseQuery(query)
	if err != nil {
		return false
	}
	for name, values := range got {
		if n, ok := fields[name]; !ok || len(values) > n {
			return false
		}
	}
	return true
}
