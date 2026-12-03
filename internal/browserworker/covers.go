package browserworker

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// maxCovered is the most secret nodes and frames a picture covers: a page
// with more is refused uncovered rather than half covered.
const maxCovered = 400

// errRefUnknown is a picture asked of a ref the page no longer has.
var errRefUnknown = errors.New("ref_unknown")

var lookRef = regexp.MustCompile(`^[fcl][0-9]{1,6}$`)

// Covered is a JPEG of the page as shown, of at most maxBytes (0: the
// model's limit), or why there's none (browser.LookUncovered, LookPayment,
// LookCode, LookSecretText). With a ref, that element is scrolled into view
// first. browse_look and the phone's watch frames both take it, never Frame. The secret nodes (password,
// card and code fields, by the page read's own rule, in every shadow root and
// same-origin frame) and every other frame, whole, are measured by CDP before
// and after the capture; the two must agree, and the boxes are painted onto
// the decoded image here, never in the page.
func (s *session) Covered(ctx context.Context, ref string, maxBytes int) ([]byte, string, error) {
	jpg, why, err := s.covered(ctx, ref, maxBytes)
	if err == nil {
		s.held.Store(&Held{JPEG: jpg, Why: why, At: time.Now()})
	}
	return jpg, why, err
}

// Held is a session's last covered picture, or why there was none, and when.
type Held struct {
	JPEG []byte
	Why  string
	At   time.Time
}

// LastCovered is the session's last covered picture, as Covered answered it,
// without touching the page: the phone's watch reads it while a step runs.
// ok is false when none was taken yet.
func (s *session) LastCovered() (Held, bool) {
	h := s.held.Load()
	if h == nil {
		return Held{}, false
	}
	return *h, true
}

func (s *session) covered(ctx context.Context, ref string, maxBytes int) ([]byte, string, error) {
	if s.closed {
		return nil, "", errors.New("the session is closed")
	}
	if ref != "" && !lookRef.MatchString(ref) {
		return nil, "", errRefUnknown
	}
	if !s.loadedNow(ctx) {
		return nil, browser.LookUncovered, nil
	}
	p, err := s.page(ctx)
	if err != nil {
		return nil, "", err
	}
	switch {
	case browser.TakesPayment(p):
		return nil, browser.LookPayment, nil
	case browser.HasCodeField(p):
		return nil, browser.LookCode, nil
	case browser.SecretInText(browser.Page{Title: p.Title, Links: p.Links}):
		return nil, browser.LookSecretText, nil
	}
	if ref != "" {
		var ev struct {
			Result struct {
				Value bool `json:"value"`
			} `json:"result"`
		}
		js := `(() => { const e = document.querySelector('[data-planque-ref="` + ref + `"]'); if (!e) return false; e.scrollIntoView({block: 'center', inline: 'center', behavior: 'instant'}); return true; })()`
		if err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": js, "returnByValue": true}, &ev); err != nil {
			return nil, "", err
		}
		if !ev.Result.Value {
			return nil, "", errRefUnknown
		}
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	// The page read's text is masked already; the picture isn't, so the
	// text is read again, unmasked, from the same walk as the covers.
	before, text, ok, err := s.secretBoxes(ctx)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, browser.LookUncovered, nil
	}
	if browser.SecretInText(browser.Page{Text: text}) {
		return nil, browser.LookSecretText, nil
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := s.c.call(ctx, s.sid, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": false}, &shot); err != nil {
		return nil, browser.LookUncovered, nil
	}
	after, text, ok, err := s.secretBoxes(ctx)
	if err != nil {
		return nil, "", err
	}
	if !ok || !browser.SameBoxes(before, after) || !s.loadedNow(ctx) {
		return nil, browser.LookUncovered, nil
	}
	if browser.SecretInText(browser.Page{Text: text}) {
		return nil, browser.LookSecretText, nil
	}
	raw, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return nil, browser.LookUncovered, nil
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, browser.LookUncovered, nil
	}
	var m struct {
		CSS struct {
			ClientWidth float64 `json:"clientWidth"`
		} `json:"cssVisualViewport"`
	}
	if err := s.c.call(ctx, s.sid, "Page.getLayoutMetrics", nil, &m); err != nil || m.CSS.ClientWidth <= 0 {
		return nil, browser.LookUncovered, nil
	}
	// Both measures are covered: a box that moved by a pixel still sits under one.
	boxes := append(append([]browser.Box{}, before...), after...)
	scale := float64(img.Bounds().Dx()) / m.CSS.ClientWidth
	jpg, ok := browser.Covered(img, boxes, scale, maxBytes)
	if !ok {
		return nil, browser.LookUncovered, nil
	}
	return jpg, "", nil
}

// loadedNow says the page has finished loading: a picture of a page still
// loading can't be trusted to have its covers where its fields will be.
func (s *session) loadedNow(ctx context.Context) bool {
	var ev struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	err := s.c.call(ctx, s.sid, "Runtime.evaluate", map[string]any{"expression": "document.readyState", "returnByValue": true}, &ev)
	return err == nil && ev.Result.Value == "complete"
}

// domNode is DOM.getDocument's node, as much of it as the covers read.
type domNode struct {
	NodeType        int        `json:"nodeType"`
	NodeValue       string     `json:"nodeValue"`
	LocalName       string     `json:"localName"`
	BackendNodeID   int        `json:"backendNodeId"`
	Attributes      []string   `json:"attributes"`
	Children        []*domNode `json:"children"`
	ShadowRoots     []*domNode `json:"shadowRoots"`
	ContentDocument *domNode   `json:"contentDocument"`
	DocumentURL     string     `json:"documentURL"`
}

func (n *domNode) attr(name string) string {
	for i := 0; i+1 < len(n.Attributes); i += 2 {
		if strings.EqualFold(n.Attributes[i], name) {
			return n.Attributes[i+1]
		}
	}
	return ""
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// secretBoxes is every box a picture covers, in document order: each password,
// card and code field (the page read's own rule, browser.SecretKind), in every
// shadow root, open or closed, and every same-origin frame; and every other
// frame whole. text is everything those same parts of the page could show,
// unmasked: every text node outside scripts and styles, and every shown
// field's value attribute, joined by spaces (a number split across elements still
// reads as one). ok is false when a box can't be measured, or there are too
// many.
func (s *session) secretBoxes(ctx context.Context) ([]browser.Box, string, bool, error) {
	var doc struct {
		Root *domNode `json:"root"`
	}
	if err := s.c.call(ctx, s.sid, "DOM.getDocument", map[string]any{"depth": -1, "pierce": true}, &doc); err != nil || doc.Root == nil {
		return nil, "", false, nil
	}
	top := originOf(doc.Root.DocumentURL)
	var nodes []int
	var text strings.Builder
	var walk func(n *domNode, origin string)
	walk = func(n *domNode, origin string) {
		if n == nil || len(nodes) > maxCovered {
			return
		}
		if n.NodeType == 3 && n.NodeValue != "" {
			text.WriteString(n.NodeValue)
			text.WriteByte(' ')
		}
		if n.NodeType == 1 {
			// A shown field's value shows; a hidden one's (a form's token)
			// and a secret field's (covered) don't.
			if v := n.attr("value"); v != "" && !strings.EqualFold(n.attr("type"), "hidden") && browser.SecretKind(n.attr("type"), n.attr("autocomplete"), n.attr("name"), n.attr("id"), n.attr("data-elements")) == "" {
				text.WriteString(v)
				text.WriteByte(' ')
			}
			switch n.LocalName {
			case "script", "style", "template", "noscript":
				return
			case "input", "textarea":
				if browser.SecretKind(n.attr("type"), n.attr("autocomplete"), n.attr("name"), n.attr("id"), n.attr("data-elements")) != "" {
					nodes = append(nodes, n.BackendNodeID)
				}
			case "iframe", "frame", "object", "embed", "portal", "fencedframe":
				// A frame from the page's own origin is read inside; any other is covered whole.
				if n.ContentDocument != nil && top != "" && originOf(n.ContentDocument.DocumentURL) == top {
					walk(n.ContentDocument, top)
				} else {
					nodes = append(nodes, n.BackendNodeID)
				}
				return
			}
		}
		for _, c := range n.ShadowRoots {
			walk(c, origin)
		}
		for _, c := range n.Children {
			walk(c, origin)
		}
	}
	walk(doc.Root, top)
	if len(nodes) > maxCovered {
		return nil, "", false, nil
	}
	var boxes []browser.Box
	for _, id := range nodes {
		var q struct {
			Quads [][]float64 `json:"quads"`
		}
		if err := s.c.call(ctx, s.sid, "DOM.getContentQuads", map[string]any{"backendNodeId": id}, &q); err != nil {
			// A node with no box isn't drawn (display: none, or outside the
			// rendered tree): nothing of it shows. Any other failure is a
			// node that can't be measured.
			if drawn, err := s.drawn(ctx, id); err != nil || drawn {
				return nil, "", false, nil
			}
			continue
		}
		for _, quad := range q.Quads {
			b, ok := browser.BoxOfQuad(quad)
			if !ok {
				return nil, "", false, nil
			}
			boxes = append(boxes, b)
		}
	}
	return boxes, strings.Join(strings.Fields(text.String()), " "), true, nil
}

// drawn says a node has a box on the page at all (getClientRects).
func (s *session) drawn(ctx context.Context, backendNodeID int) (bool, error) {
	var r struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := s.c.call(ctx, s.sid, "DOM.resolveNode", map[string]any{"backendNodeId": backendNodeID}, &r); err != nil || r.Object.ObjectID == "" {
		return false, errors.New("the node couldn't be resolved")
	}
	defer func() {
		_ = s.c.call(context.WithoutCancel(ctx), s.sid, "Runtime.releaseObject", map[string]any{"objectId": r.Object.ObjectID}, nil)
	}()
	var ev struct {
		Result struct {
			Value float64 `json:"value"`
		} `json:"result"`
	}
	if err := s.c.call(ctx, s.sid, "Runtime.callFunctionOn", map[string]any{
		"objectId": r.Object.ObjectID, "functionDeclaration": "function () { return Element.prototype.getClientRects.call(this).length; }", "returnByValue": true,
	}, &ev); err != nil {
		return false, err
	}
	return ev.Result.Value > 0, nil
}
