package browserworker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// What a page wrote into its own address. Many a page keeps in its address
// what it shows: a region, a tab, a filter. Such a value's name can read as a
// credential's (area_code), and then it's hidden from the taf (browser.MaskURL).
// Where the value came from tells the two apart: a sign-in's code is brought to
// the browser, and a place is written by the page once it's open. So the worker
// says which of the address's pairs its page wrote itself (browser.Page.Wrote).
//
// A pair is said only where all of this holds. Whatever can't be asked, or came
// too late to be, says nothing, and the value is hidden as before:
//
//   - The browser said that the address changed with no page loaded, since the
//     document opened, and the pair wasn't there before that.
//   - Its value stood in no address that a page or a frame was loaded with or
//     sent through in this session: each redirect, the page that led there, a
//     window's, and what the taf or its person opened.
//   - Nothing was typed in this session, its person did nothing by hand in the
//     live view, no form was sent and no window was opened; and no sign-in that
//     was kept is for the page's site.
//   - Only the page's own origin sent it a message, and it has no worker,
//     stream or socket of its own.
//   - The value is in no cookie, in nothing that the page keeps, and in no
//     answer that may be made for one visitor: one that was asked for with a
//     cookie, a header of the page's own or by anything but a GET, came by a
//     redirect, set a cookie, or says itself that it isn't to be stored.
//   - No link on the page has it hidden.
//
// It's kept as the events come in, in their order (follow), as asks and acts
// are: the handlers run in none.
type written struct {
	// through are the addresses that pages were loaded with or sent through.
	through []string
	// at is the page's address now, and opened: the next page is asked for by
	// its address, so the one before it led nowhere.
	at     string
	opened bool
	// ended: nothing more is said in this session.
	ended bool
	// barred: nothing is said of this document.
	barred bool
	// tab is the tab's own target: any other page is a window that was opened.
	tab string
	// pairs are those the page wrote, as they stand in its address, and gone
	// those that were found to come from elsewhere.
	pairs, gone map[string]bool
	// answers are the document's requests, by session and id.
	answers map[string]*answered
	// asking is how many of its changes are still being looked at.
	asking int
}

type answered struct {
	session, id string
	// loader is the document it was asked for by, "" where that isn't known yet.
	loader string
	// own: it may be made for one visitor. came: an answer began.
	own, came bool
	// head is what its headers say, and the address it was sent on to.
	head string
}

// throughMost is how many addresses a session keeps, and answersMost how many
// requests a document: past either, nothing is said. wroteMost is how many
// pairs are told, and writtenWait how long a read takes for them at most.
const (
	throughMost = 400
	answersMost = 1000
	wroteMost   = 20
	writtenWait = 2 * time.Second
)

// pass keeps an address that something was loaded with. c.mu is held.
func (w *written) pass(address string) {
	if address == "" || address == "about:blank" || slices.Contains(w.through, address) {
		return
	}
	if len(w.through) >= throughMost {
		w.ended = true
		return
	}
	w.through = append(w.through, address)
}

// document is a new page of the tab's. c.mu is held.
func (w *written) document(address, loader string) {
	if !w.opened {
		w.pass(w.at)
	}
	w.pass(address)
	w.at, w.opened, w.barred = address, false, false
	w.pairs, w.gone = nil, nil
	// Its own first answers came before it was said to be there.
	for k, a := range w.answers {
		if a.loader != "" && a.loader != loader {
			delete(w.answers, k)
		}
	}
}

// valueOf is a pair's value, as written and as read.
func valueOf(pair string) (raw, plain string) {
	_, raw, _ = strings.Cut(pair, "=")
	plain = raw
	if p, err := url.QueryUnescape(raw); err == nil {
		plain = p
	}
	return raw, plain
}

// has says whether text holds the value, as written, as read, or as a page, a
// string in JSON or an address would write it. Each is read piece by piece, so
// a "50% off" elsewhere in the text hides nothing.
func has(text, raw, plain string) bool {
	if raw == "" {
		return true // a pair with no value says nothing that was hidden
	}
	holds := func(text string) bool { return strings.Contains(text, raw) || strings.Contains(text, plain) }
	if holds(text) {
		return true
	}
	for _, read := range []func(string) string{html.UnescapeString, unescapeJSON, unescapeAddress} {
		if text = read(text); holds(text) {
			return true
		}
	}
	return holds(strings.ReplaceAll(text, "+", " "))
}

var (
	jsonEscape    = regexp.MustCompile(`\\(?:u[0-9A-Fa-f]{4}|["\\/])`)
	addressEscape = regexp.MustCompile(`(?:%[0-9A-Fa-f]{2})+`)
)

// unescapeJSON is text with what a string in JSON escapes read, where it can stand
// in an address's value: a \u of four, a quote, a slash.
func unescapeJSON(text string) string {
	return jsonEscape.ReplaceAllStringFunc(text, func(e string) string {
		if e[1] != 'u' {
			return e[1:]
		}
		r, _ := strconv.ParseUint(e[2:], 16, 32)
		return string(rune(r))
	})
}

// unescapeAddress is text with each %XX in it read, and a % that stands for itself
// left.
func unescapeAddress(text string) string {
	return addressEscape.ReplaceAllStringFunc(text, func(e string) string {
		read, err := url.PathUnescape(e)
		if err != nil {
			return e
		}
		return read
	})
}

// followWritten keeps written with an event. c.mu is held.
func (c *chrome) followWritten(m cdpMessage) {
	w := &c.wrote
	key := func(id string) string { return m.SessionID + " " + id }
	switch m.Method {
	case "Fetch.requestPaused", "Network.requestWillBeSent":
		var p struct {
			LoaderID     string `json:"loaderId"`
			RequestID    string `json:"requestId"`
			Type         string `json:"type"`
			ResourceType string `json:"resourceType"`
			Request      struct {
				URL      string            `json:"url"`
				Fragment string            `json:"urlFragment"`
				Method   string            `json:"method"`
				Headers  map[string]string `json:"headers"`
			} `json:"request"`
			Redirect *struct {
				URL string `json:"url"`
			} `json:"redirectResponse"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			w.ended = true
			return
		}
		get := strings.EqualFold(p.Request.Method, "GET")
		if p.Type+p.ResourceType == "Document" {
			w.pass(p.Request.URL + p.Request.Fragment)
			if p.Redirect != nil {
				w.pass(p.Redirect.URL)
			}
			for k, v := range p.Request.Headers {
				if strings.EqualFold(k, "Referer") {
					w.pass(v)
				}
			}
			if !get {
				w.ended = true // a form was sent
			}
		}
		if m.Method != "Network.requestWillBeSent" || p.RequestID == "" {
			return
		}
		a := w.answer(key(p.RequestID), m.SessionID, p.RequestID)
		if a == nil {
			return
		}
		a.loader = p.LoaderID
		if p.Redirect != nil {
			// The page reads where its request ended.
			a.own, a.head = true, a.head+p.Request.URL+"\n"
		}
		a.own = a.own || !get
		for k := range p.Request.Headers {
			a.own = a.own || !anybodys(k)
		}
	case "Network.requestWillBeSentExtraInfo":
		// The headers as they went, with the cookies that no page is told of.
		var p struct {
			RequestID string            `json:"requestId"`
			Headers   map[string]string `json:"headers"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			w.barred = true
			return
		}
		for k := range p.Headers {
			if strings.EqualFold(k, "Cookie") || strings.EqualFold(k, "Authorization") {
				if a := w.answer(key(p.RequestID), m.SessionID, p.RequestID); a != nil {
					a.own = true
				}
			}
		}
	case "Network.responseReceivedExtraInfo", "Network.responseReceived":
		var p struct {
			RequestID string            `json:"requestId"`
			Headers   map[string]string `json:"headers"`
			Response  struct {
				Headers map[string]string `json:"headers"`
			} `json:"response"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			w.barred = true
			return
		}
		if a := w.answer(key(p.RequestID), m.SessionID, p.RequestID); a != nil {
			a.came = true
			for _, headers := range []map[string]string{p.Headers, p.Response.Headers} {
				for k, v := range headers {
					a.head += k + ": " + v + "\n"
					a.own = a.own || strings.EqualFold(k, "Set-Cookie") || strings.EqualFold(k, "Cache-Control") && oneVisitors(v)
				}
			}
		}
	case "Network.eventSourceMessageReceived", "Network.webSocketCreated", "Network.webTransportCreated":
		w.barred = true
	case "Page.frameRequestedNavigation":
		var p struct {
			URL    string `json:"url"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(m.Params, &p) != nil || strings.HasPrefix(p.Reason, "formSubmission") {
			w.ended = true
		}
		w.pass(p.URL)
	case "Page.windowOpen":
		w.ended = true
	case "Target.attachedToTarget":
		var p attachedTarget
		switch err := json.Unmarshal(m.Params, &p); {
		case err != nil:
			w.ended = true
		case p.TargetInfo.Type == "page" && w.tab == "":
			w.tab = p.TargetInfo.TargetID
		case p.TargetInfo.Type == "page":
			w.ended = w.ended || p.TargetInfo.TargetID != w.tab
		case p.TargetInfo.Type != "iframe":
			w.barred = true // a worker's answers aren't read here
		}
	case "Page.navigatedWithinDocument":
		var p struct {
			FrameID string `json:"frameId"`
			URL     string `json:"url"`
		}
		w.asking++ // until watchWritten has looked
		switch err := json.Unmarshal(m.Params, &p); {
		case err != nil:
			w.barred = true
		case p.FrameID == c.acts.page.ID:
			w.moved(p.URL)
		default:
			w.pass(p.URL)
		}
	case "Page.frameNavigated":
		var p struct {
			Frame struct {
				ParentID string `json:"parentId"`
				LoaderID string `json:"loaderId"`
				URL      string `json:"url"`
				Fragment string `json:"urlFragment"`
			} `json:"frame"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			w.ended = true
			return
		}
		if address := p.Frame.URL + p.Frame.Fragment; p.Frame.ParentID == "" {
			w.document(address, p.Frame.LoaderID)
		} else {
			w.pass(address)
		}
	}
}

// answer is a request of the document's, or nil past the limit, which bars it.
func (w *written) answer(key, session, id string) *answered {
	if a, ok := w.answers[key]; ok {
		return a
	}
	if len(w.answers) >= answersMost {
		w.barred = true
		return nil
	}
	if w.answers == nil {
		w.answers = map[string]*answered{}
	}
	a := &answered{session: session, id: id}
	w.answers[key] = a
	return a
}

// anybodys: a request header that a browser writes by itself for any visitor.
// Any other is the page's own, and may say who asks.
func anybodys(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "accept", "accept-encoding", "accept-language", "cache-control", "content-type", "if-modified-since", "if-none-match",
		"origin", "pragma", "range", "referer", "upgrade-insecure-requests", "user-agent", "x-requested-with":
		return true
	}
	return strings.HasPrefix(name, "sec-")
}

// oneVisitors: an answer's Cache-Control says that it's for this visitor alone.
func oneVisitors(control string) bool {
	control = strings.ToLower(control)
	return strings.Contains(control, "no-store") || strings.Contains(control, "private")
}

// moved keeps a change of the tab's own address that loaded no page, with those
// of its hidden pairs that no address before held. c.mu is held.
func (w *written) moved(address string) {
	now := map[string]bool{}
	for _, p := range browser.HiddenPairs(address) {
		raw, plain := valueOf(p)
		now[p] = w.pairs[p] || !w.gone[p] &&
			!slices.ContainsFunc(w.through, func(t string) bool { return has(t, raw, plain) })
		if !now[p] {
			delete(now, p)
		}
	}
	w.at, w.pairs = address, now
}

// typed: something was typed in the session, or its person did something there.
func (c *chrome) typed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wrote.ended = true
}

// asked: an address was asked for, by the taf or by its person.
func (c *chrome) asked(address string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wrote.opened = true
	c.wrote.pass(address)
}

// watchWritten looks at a pair the moment the page writes it: what the page
// keeps then may be gone by the read.
func (s *session) watchWritten(m cdpMessage) {
	if m.Method != "Page.navigatedWithinDocument" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer func() {
		s.c.mu.Lock()
		s.c.wrote.asking--
		s.c.mu.Unlock()
	}()
	s.sieve(ctx)
}

// sieve takes out the pairs whose value the page had from elsewhere: a cookie,
// what it keeps, an answer made for one visitor. Where one of them can't be
// read, none stays.
func (s *session) sieve(ctx context.Context) {
	c := s.c
	c.mu.Lock()
	pairs := make([]string, 0, len(c.wrote.pairs))
	for p := range c.wrote.pairs {
		pairs = append(pairs, p)
	}
	var own []answered
	for _, a := range c.wrote.answers {
		if a.own && a.came {
			own = append(own, *a)
		}
	}
	c.mu.Unlock()
	if len(pairs) == 0 {
		return
	}
	kept, ok := s.keptByPage(ctx)
	for _, a := range own {
		if !ok {
			break
		}
		var body string
		if body, ok = s.answerOf(ctx, a); ok {
			kept = append(kept, a.head, body)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range pairs {
		raw, plain := valueOf(p)
		if !ok || slices.ContainsFunc(kept, func(t string) bool { return has(t, raw, plain) }) {
			delete(c.wrote.pairs, p)
			if c.wrote.gone == nil {
				c.wrote.gone = map[string]bool{}
			}
			c.wrote.gone[p] = true
		}
	}
}

// answerOf is what a request was answered, or false where that can't be read,
// as one that's still coming in.
func (s *session) answerOf(ctx context.Context, a answered) (string, bool) {
	var body struct {
		Body   string `json:"body"`
		Base64 bool   `json:"base64Encoded"`
	}
	if err := s.c.call(ctx, a.session, "Network.getResponseBody", map[string]any{"requestId": a.id}, &body); err != nil {
		return "", false
	}
	if body.Base64 {
		b, err := base64.StdEncoding.DecodeString(body.Body)
		return string(b), err == nil
	}
	return body.Body, true
}

// writtenWorld is a world of its own for messagesJS and keptJS: no script of
// the page's reads or writes there.
const writtenWorld = "planque-written"

// messagesJS notes on the tab's own page that another origin sent it a message,
// or one of its own site's frames, which can pass it on. It runs before any
// script of theirs. A frame of another site can't reach the page's, and has to
// send it a message of its own.
const messagesJS = `globalThis.__planqueFrom = new Set();
addEventListener('message', e => {
  if (e.origin !== location.origin) try { top.__planqueFrom.add('other'); } catch {}
}, true);`

// keptJS is what the page keeps in the browser, where its links go, and
// whether only its own origin sent it messages. It answers null where it keeps
// something that isn't read here, or has too much to say.
const keptJS = `(async () => {
  if (!globalThis.__planqueFrom || __planqueFrom.size) return null;
  const kept = [window.name], links = [];
  for (const store of [localStorage, sessionStorage])
    for (let i = 0; i < store.length; i++) { const k = store.key(i); kept.push(k, store.getItem(k)); }
  if ((await indexedDB.databases()).length || (globalThis.caches && (await caches.keys()).length)) return null;
  for (const a of document.querySelectorAll('a[href]')) if (a.href.includes('=')) links.push(a.href);
  return links.length > 5000 ? null : {kept, links};
})()`

// keptByPage is what the browser keeps on any site, and the page on its own,
// with each of its links that has something hidden in it; or false where that
// can't be read, or another origin sent the page a message.
func (s *session) keptByPage(ctx context.Context) ([]string, bool) {
	var jar struct {
		Cookies []struct {
			Value string `json:"value"`
		} `json:"cookies"`
	}
	if err := s.c.call(ctx, s.sid, "Storage.getCookies", nil, &jar); err != nil {
		return nil, false
	}
	var world struct {
		ID int64 `json:"executionContextId"`
	}
	if err := s.c.call(ctx, s.sid, "Page.createIsolatedWorld", map[string]any{"frameId": s.target, "worldName": writtenWorld}, &world); err != nil {
		return nil, false
	}
	var ev struct {
		Result struct {
			Value *struct {
				Kept  []string `json:"kept"`
				Links []string `json:"links"`
			} `json:"value"`
		} `json:"result"`
		Exception *struct{} `json:"exceptionDetails"`
	}
	if err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": keptJS, "contextId": world.ID, "returnByValue": true, "awaitPromise": true}, &ev); err != nil ||
		ev.Exception != nil || ev.Result.Value == nil {
		return nil, false
	}
	kept := ev.Result.Value.Kept
	for _, c := range jar.Cookies {
		kept = append(kept, c.Value)
	}
	for _, l := range ev.Result.Value.Links {
		if browser.AnswerURL(l) != l {
			kept = append(kept, l)
		}
	}
	return kept, true
}

// pageWrote are the hidden pairs of the page's address, at, that it wrote
// there itself.
func (s *session) pageWrote(ctx context.Context, at string) []string {
	ctx, cancel := context.WithTimeout(ctx, writtenWait)
	defer cancel()
	for {
		s.c.mu.Lock()
		asking, none := s.c.wrote.asking > 0, len(s.c.wrote.pairs) == 0
		s.c.mu.Unlock()
		if none {
			return nil
		}
		if !asking {
			break
		}
		if ctx.Err() != nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	s.sieve(ctx)
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	w := &s.c.wrote
	page, err := url.Parse(w.at)
	if err != nil || w.ended || w.barred || w.asking > 0 || w.at != at || s.c.acts.kept[siteOf(page)] {
		return nil
	}
	var out []string
	all := browser.HiddenPairs(w.at)
	for _, pair := range all {
		if !w.pairs[pair] || slices.Contains(out, pair) {
			continue
		}
		// A value that stays hidden beside it is hidden in the whole address.
		raw, _ := valueOf(pair)
		if slices.ContainsFunc(all, func(o string) bool { r, _ := valueOf(o); return r == raw && !w.pairs[o] }) {
			continue
		}
		if len(out) == wroteMost {
			return nil
		}
		out = append(out, pair)
	}
	return out
}
