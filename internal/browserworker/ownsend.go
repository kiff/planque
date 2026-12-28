package browserworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/url"
	"slices"
	"strconv"
	"strings"

	_ "embed"

	"github.com/kiff/planque/internal/browser"
)

// What a page's script sends, said as a form's mark (browser.FormMark): the
// request itself is read, and never the control that sent it. The mark is
// whole, each name with its count, only where every value the request carries
// is accounted for: a quantity, or a value that stood in the page's own markup
// before the step. Anywhere else it says its site alone, and its person is
// asked. It's what's known that is listed, never what's personal.

//go:embed own.js
var ownJS string

// quantity says whether v is how many of a thing: a whole number of at most
// three digits, written as one. KIFF reads it the same.
func quantity(v string) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n >= 0 && len(v) <= 3 && v == strconv.Itoa(n)
}

// typedText is what steps typed that isn't a quantity: every text of the
// session, and the document that the last one went into.
type typedText struct {
	texts []string
	doc   string
}

// note keeps what a step typed into the document loader.
func (t *typedText) note(step browser.Step, loader string) {
	if v := strings.TrimSpace(step.Value); step.Fill != "" && v != "" && !quantity(v) {
		t.texts, t.doc = append(t.texts, v), loader
	}
}

// in says one of values carries a text that a step typed: a page may write it
// into its own markup, and it stays what somebody typed.
func (t typedText) in(values []string) bool {
	for _, v := range values {
		for _, text := range t.texts {
			if strings.Contains(strings.ToLower(v), strings.ToLower(text)) {
				return true
			}
		}
	}
	return false
}

// ownMark is the mark of a held request: whole where known answers for every
// value of it that isn't a quantity, and its site alone anywhere else. A
// document that somebody typed into (typedHere) gives none whole: its script
// may have sent the text already, by a read that nothing holds.
func ownMark(p requestPaused, u *url.URL, pairs, query []heldPair, typedHere bool, known func([]string) ([]bool, error)) browser.FormMark {
	alone := browser.FormMark{Host: sendOrigin(u)}
	enctype := sentAs(p)
	if typedHere || known == nil || u.Scheme != "https" || !strings.EqualFold(p.Request.Method, "POST") || enctype == "" {
		return alone
	}
	mark := browser.FormMark{Method: "post", Action: sendOrigin(u) + formPath(u), Enctype: enctype, Fields: map[string]int{}}
	var ask []string
	for _, f := range pairs {
		mark.Fields[f.name]++
		ask = append(ask, f.value)
	}
	for _, f := range query {
		ask = append(ask, f.value)
	}
	unknown := ask[:0:0]
	for _, v := range ask {
		if v != "" && !quantity(v) {
			unknown = append(unknown, v)
		}
	}
	if len(mark.Fields) == 0 || !browser.FormFields(mark) {
		return alone
	}
	if len(unknown) > 0 {
		stood, err := known(unknown)
		if err != nil || len(stood) != len(unknown) {
			return alone
		}
		for _, ok := range stood {
			if !ok {
				return alone
			}
		}
	}
	return mark
}

// sentAs is how a request's body is written, where a mark names that way.
func sentAs(p requestPaused) string {
	for k, v := range p.Request.Headers {
		if strings.EqualFold(k, "Content-Type") {
			if mt, _, err := mime.ParseMediaType(v); err == nil && (mt == browser.FormURLEncoded || mt == browser.FormMultipart) {
				return mt
			}
		}
	}
	return ""
}

// bodyPart is one part of a body in parts: its headers, and its value.
type bodyPart struct {
	name, value string
	header      map[string][]string
}

// boundaryOf is what stands between the parts of a body in parts, "" for any
// other body.
func boundaryOf(headers map[string]string) string {
	for k, v := range headers {
		if strings.EqualFold(k, "Content-Type") {
			if mt, params, err := mime.ParseMediaType(v); err == nil && mt == browser.FormMultipart {
				return params["boundary"]
			}
		}
	}
	return ""
}

// bodyParts are a body's parts, or false for one that isn't whole, has more in
// it than its parts, or has a file in it.
func bodyParts(body, bound string) ([]bodyPart, bool) {
	if bound == "" || !strings.HasPrefix(body, "--"+bound+"\r\n") || !strings.HasSuffix(body, "--"+bound+"--\r\n") {
		return nil, false
	}
	var parts []bodyPart
	r := multipart.NewReader(strings.NewReader(body), bound)
	for {
		part, err := r.NextRawPart()
		if errors.Is(err, io.EOF) {
			return parts, true
		}
		if err != nil || part.FormName() == "" || part.FileName() != "" {
			return nil, false
		}
		value, err := io.ReadAll(part)
		if err != nil {
			return nil, false
		}
		parts = append(parts, bodyPart{strings.ReplaceAll(part.FormName(), "%22", `"`), string(value), part.Header})
	}
}

// multipartPairs is a body in parts as its fields.
func multipartPairs(body, bound string) ([]heldPair, bool) {
	parts, ok := bodyParts(body, bound)
	var pairs []heldPair
	for _, p := range parts {
		pairs = append(pairs, heldPair{p.name, p.value})
	}
	return pairs, ok && fieldsFit(pairs)
}

// keepOwn has frame's isolated world keep what stands in its markup now, and
// answers the world: 0 when it can't.
func (s *session) keepOwn(ctx context.Context, frame string) int64 {
	var world struct {
		ID int64 `json:"executionContextId"`
	}
	if s.c.call(ctx, s.sid, "Page.createIsolatedWorld", map[string]any{"frameId": frame, "worldName": "planque-own", "grantUniveralAccess": false}, &world) != nil {
		return 0
	}
	if _, err := s.inWorld(ctx, world.ID, ownJS+";''"); err != nil {
		return 0
	}
	return world.ID
}

// stood says which of values stood in the markup that world kept.
func (s *session) stood(ctx context.Context, world int64, values []string) ([]bool, error) {
	arg, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	text, err := s.inWorld(ctx, world, "planqueOwn("+string(arg)+")")
	if err != nil {
		return nil, err
	}
	var out []bool
	return out, json.Unmarshal([]byte(text), &out)
}

// markOf is the mark of the request p that sid's page paused, read against the
// markup its step began on. A request of another target, of a frame inside the
// page, or of a document that isn't the one read, has its site alone.
func (s *session) markOf(ctx context.Context, sid string, p requestPaused, u *url.URL, pairs, query []heldPair) browser.FormMark {
	s.holds.mu.Lock()
	typed := typedText{texts: slices.Clone(s.holds.typed.texts)}
	own, of, typedHere := s.holds.own, s.holds.snapOf, s.holds.byHand || s.holds.typed.doc != "" && s.holds.typed.doc == s.holds.doc
	s.holds.mu.Unlock()
	var known func([]string) ([]bool, error)
	if own != 0 && sid == s.sid && p.FrameID == of {
		known = func(values []string) ([]bool, error) {
			if typed.in(values) {
				return nil, nil
			}
			return s.stood(ctx, own, values)
		}
	}
	return ownMark(p, u, pairs, query, typedHere, known)
}

// typedHere notes what a step typed, before it acts.
func (s *session) typedHere(step browser.Step) {
	s.holds.mu.Lock()
	defer s.holds.mu.Unlock()
	s.holds.typed.note(step, s.holds.doc)
}

// inWorld runs expression in one of the main frame's isolated worlds.
func (s *session) inWorld(ctx context.Context, world int64, expression string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, holdCheckWait)
	defer cancel()
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		Exception *struct{} `json:"exceptionDetails"`
	}
	if err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": expression, "contextId": world, "returnByValue": true}, &ev); err != nil {
		return "", err
	}
	if ev.Exception != nil {
		return "", errors.New("the page's markup couldn't be read")
	}
	return ev.Result.Value, nil
}
