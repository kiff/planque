package browserworker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"net/url"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// maxCovered is the most secret nodes and frames a picture covers: a page
// with more is refused uncovered rather than half covered.
const maxCovered = 400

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
		s.held.Store(&browser.Held{JPEG: jpg, Why: why, At: time.Now()})
	}
	return jpg, why, err
}

// LastCovered is the session's last covered picture, as Covered answered it,
// without touching the page: the phone's watch reads it while a step runs.
// ok is false when none was taken yet.
func (s *session) LastCovered(context.Context) (browser.Held, bool, error) {
	h := s.held.Load()
	if h == nil {
		return browser.Held{}, false, nil
	}
	return *h, true, nil
}

func (s *session) covered(ctx context.Context, ref string, maxBytes int) ([]byte, string, error) {
	if s.closed {
		return nil, "", errors.New("the session is closed")
	}
	if ref != "" && !browser.LookRef.MatchString(ref) {
		return nil, "", browser.ErrRefUnknown
	}
	// A tab not shown, a sensitive site and a page still loading are refused
	// before the page is read.
	first := browser.LookFacts{Hidden: s.hiddenNow(ctx), Sensitive: s.sensitiveNow(ctx), Loading: !s.loadedNow(ctx)}
	if why := browser.LookWhy(first); why != "" {
		return nil, why, nil
	}
	p, err := s.page(ctx)
	if err != nil {
		return nil, "", err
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
			return nil, "", browser.ErrRefUnknown
		}
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	// The page read's text is masked already; the picture isn't, so the
	// text is read again, unmasked, from the same walk as the covers.
	before, err := s.walkCovers(ctx)
	if err != nil {
		return nil, "", err
	}
	if why := browser.LookWhy(lookFacts(p, before, true)); why != "" {
		return nil, why, nil
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := s.c.call(ctx, s.sid, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": false}, &shot); err != nil {
		return nil, browser.LookUncovered, nil
	}
	after, err := s.walkCovers(ctx)
	if err != nil {
		return nil, "", err
	}
	still := browser.SameBoxes(before.boxes, after.boxes) && s.loadedNow(ctx) && !s.hiddenNow(ctx)
	if why := browser.LookWhy(lookFacts(p, after, still)); why != "" {
		return nil, why, nil
	}
	raw, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return nil, browser.LookUncovered, nil
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, browser.LookUncovered, nil
	}
	scale, ok := s.pictureScale(ctx, img.Bounds().Dx(), img.Bounds().Dy())
	if !ok {
		return nil, browser.LookUncovered, nil
	}
	// Both measures are covered: a box that moved by a pixel still sits under one.
	boxes := append(append([]browser.Box{}, before.boxes...), after.boxes...)
	jpg, ok := browser.Covered(img, boxes, scale, maxBytes)
	if !ok {
		return nil, browser.LookUncovered, nil
	}
	return jpg, "", nil
}

// lookFacts are the page's facts after a walk: its read's payment and code
// signs, joined with the walk's (a drawn card or code field, a payment
// frame, anywhere the walk reaches), and secret text in its title, links
// and the walk's unmasked text. still is false when the page changed since
// the first walk.
func lookFacts(p browser.Page, w walked, still bool) browser.LookFacts {
	return browser.LookFacts{
		Payment:    browser.TakesPayment(p) || w.card || w.payFrame,
		Code:       browser.HasCodeField(p) || w.code,
		SecretText: browser.SecretInText(browser.Page{Title: p.Title, Links: p.Links}) || browser.SecretInText(browser.Page{Text: w.text}),
		Unmeasured: !w.measured || !still,
	}
}

// hiddenNow says the tab isn't shown, read in the worker's isolated world,
// where the page can't redefine it. It's never brought forward for a
// picture. Anything but "visible", or a failed read, is hidden.
func (s *session) hiddenNow(ctx context.Context) bool {
	id, err := s.treeContext(ctx)
	if err != nil {
		return true
	}
	raw, err := s.treeEval(ctx, id, "document.visibilityState")
	if err != nil {
		return true
	}
	var v string
	return json.Unmarshal(raw, &v) != nil || v != "visible"
}

// sensitiveNow says the page is on a sensitive site, by its document's
// address as CDP gives it. An address that can't be read is sensitive.
func (s *session) sensitiveNow(ctx context.Context) bool {
	var doc struct {
		Root struct {
			DocumentURL string `json:"documentURL"`
		} `json:"root"`
	}
	if err := s.c.call(ctx, s.sid, "DOM.getDocument", map[string]any{"depth": 0}, &doc); err != nil {
		return true
	}
	u, err := url.Parse(doc.Root.DocumentURL)
	if err != nil {
		return true
	}
	return browser.SensitiveHost(u.Hostname())
}

// pictureScale is the picture's pixels per CSS pixel. The screenshot is the
// whole window, a scrollbar included where one shows, so it's measured
// against the window's innerWidth and innerHeight, never the page's
// clientWidth, which leaves the scrollbar out. They're read in the worker's
// isolated world, where the page can't redefine them, and the page must
// not be pinch-zoomed: ok is false otherwise, or when the two axes disagree.
func (s *session) pictureScale(ctx context.Context, imgW, imgH int) (float64, bool) {
	var m struct {
		Visual struct {
			Scale   float64 `json:"scale"`
			OffsetX float64 `json:"offsetX"`
			OffsetY float64 `json:"offsetY"`
		} `json:"cssVisualViewport"`
	}
	if err := s.c.call(ctx, s.sid, "Page.getLayoutMetrics", nil, &m); err != nil || m.Visual.Scale != 1 || m.Visual.OffsetX != 0 || m.Visual.OffsetY != 0 {
		return 0, false
	}
	id, err := s.treeContext(ctx)
	if err != nil {
		return 0, false
	}
	raw, err := s.treeEval(ctx, id, "[window.innerWidth, window.innerHeight]")
	if err != nil {
		return 0, false
	}
	var wh []float64
	if json.Unmarshal(raw, &wh) != nil || len(wh) != 2 {
		return 0, false
	}
	return browser.PictureScale(imgW, imgH, wh[0], wh[1])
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

// has says the node carries the attribute, with any value.
func (n *domNode) has(name string) bool {
	for i := 0; i+1 < len(n.Attributes); i += 2 {
		if strings.EqualFold(n.Attributes[i], name) {
			return true
		}
	}
	return false
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// walked is one walk of the page for a picture: the boxes it covers (each
// drawn password field, and every frame of another origin, whole), in
// document order; everything those same parts of the page could show,
// unmasked (every text node outside scripts and styles, and every shown
// field's value, joined by spaces, so a number split across elements still
// reads as one); whether a drawn card or code field, or a payment frame, is
// anywhere it reaches; and measured, false when a cover can't be measured or
// there are too many.
type walked struct {
	boxes      []browser.Box
	text       string
	measured   bool
	card, code bool
	payFrame   bool
}

// labelable are the elements a <label> labels (an input that isn't hidden,
// too).
var labelable = map[string]bool{"input": true, "select": true, "textarea": true, "button": true, "meter": true, "output": true, "progress": true}

// labelTexts is the text of each field's <label>s, by the field's backend
// node, as a browser's el.labels finds them: a label's for names an element
// by id in the label's own document or shadow root (the first with that id,
// which must be labelable), and a label without for labels the first
// labelable element inside it.
func labelTexts(root *domNode) map[int]string {
	out := map[int]string{}
	count := map[int]int{}
	isLabelable := func(n *domNode) bool {
		return n != nil && n.NodeType == 1 && labelable[n.LocalName] && !(n.LocalName == "input" && strings.EqualFold(n.attr("type"), "hidden"))
	}
	var scope func(r *domNode)
	scope = func(r *domNode) {
		byID := map[string]*domNode{}
		var labels []*domNode
		var visit func(n *domNode)
		visit = func(n *domNode) {
			if n == nil {
				return
			}
			if n.NodeType == 1 {
				if id := n.attr("id"); id != "" {
					if _, ok := byID[id]; !ok {
						byID[id] = n
					}
				}
				if n.LocalName == "label" {
					labels = append(labels, n)
				}
			}
			for _, c := range n.ShadowRoots {
				scope(c)
			}
			if n.ContentDocument != nil {
				scope(n.ContentDocument)
			}
			for _, c := range n.Children {
				visit(c)
			}
		}
		visit(r)
		for _, l := range labels {
			var target *domNode
			if l.has("for") {
				target = byID[l.attr("for")]
			} else {
				target = firstLabelable(l, isLabelable)
			}
			// A field is read by its first LookLabelsMost labels, each cut to
			// LookLabelChars: nested labels all label one field, and their
			// text, read whole, grows with the square of their number.
			if !isLabelable(target) || count[target.BackendNodeID] >= browser.LookLabelsMost {
				continue
			}
			count[target.BackendNodeID]++
			out[target.BackendNodeID] += " " + textOf(l, browser.LookLabelChars)
		}
	}
	scope(root)
	return out
}

// firstLabelable is the first labelable element inside n, in its own tree.
func firstLabelable(n *domNode, isLabelable func(*domNode) bool) *domNode {
	for _, c := range n.Children {
		if isLabelable(c) {
			return c
		}
		if f := firstLabelable(c, isLabelable); f != nil {
			return f
		}
	}
	return nil
}

// textOf is the first most code points of the text inside n, in its own
// tree, as its textContent; the walk stops there.
func textOf(n *domNode, most int) string {
	var b strings.Builder
	left := most
	var walk func(n *domNode) bool
	walk = func(n *domNode) bool {
		if n.NodeType == 3 {
			for _, r := range n.NodeValue {
				if left == 0 {
					return false
				}
				b.WriteRune(r)
				left--
			}
		}
		for _, c := range n.Children {
			if !walk(c) {
				return false
			}
		}
		return left > 0
	}
	walk(n)
	return b.String()
}

// notField are the input types that aren't fields a picture could show a
// secret in.
var notField = map[string]bool{"hidden": true, "submit": true, "button": true, "image": true, "reset": true, "file": true}

// walkCovers walks the page as tafs' vectors/page-look.json reads it: every
// input, select and textarea, in every shadow root, open or closed, and every
// same-origin frame; any other frame is covered whole and never read inside.
// A field's kind is browser.SecretKind's. A card or code field counts when
// it's drawn, and one that can't be measured counts too.
func (s *session) walkCovers(ctx context.Context) (walked, error) {
	var doc struct {
		Root *domNode `json:"root"`
	}
	if err := s.c.call(ctx, s.sid, "DOM.getDocument", map[string]any{"depth": -1, "pierce": true}, &doc); err != nil || doc.Root == nil {
		return walked{}, nil
	}
	top := originOf(doc.Root.DocumentURL)
	labels := labelTexts(doc.Root)
	var w walked
	var covers, secrets []int // secrets: card and code fields, which refuse the picture when drawn
	var kinds []string
	var text strings.Builder
	var walk func(n *domNode)
	walk = func(n *domNode) {
		if n == nil || len(covers)+len(secrets) > maxCovered {
			return
		}
		if n.NodeType == 3 && n.NodeValue != "" {
			text.WriteString(n.NodeValue)
			text.WriteByte(' ')
		}
		if n.NodeType == 1 {
			kind := ""
			switch n.LocalName {
			case "input", "select", "textarea":
				if !notField[strings.ToLower(n.attr("type"))] {
					kind = browser.SecretKind(n.attr("type"), n.attr("autocomplete"), n.attr("name"), n.attr("id"), n.attr("aria-label"), n.attr("placeholder"), n.attr("data-elements"), labels[n.BackendNodeID], n.has("data-planque-was-password"))
				}
			}
			// A shown field's value shows; a hidden one's (a form's token)
			// and a secret field's don't.
			if v := n.attr("value"); v != "" && !strings.EqualFold(n.attr("type"), "hidden") && kind == "" {
				text.WriteString(v)
				text.WriteByte(' ')
			}
			switch n.LocalName {
			case "script", "style", "template", "noscript":
				return
			case "input", "select", "textarea":
				switch kind {
				case "password":
					covers = append(covers, n.BackendNodeID)
				case "card", "code":
					secrets = append(secrets, n.BackendNodeID)
					kinds = append(kinds, kind)
				}
			case "iframe", "frame", "object", "embed", "portal", "fencedframe":
				src := n.attr("src")
				if src == "" {
					src = n.attr("data")
				}
				if browser.PaymentFrameOf(src, n.attr("name"), n.attr("title")) {
					w.payFrame = true
				}
				// A frame from the page's own origin is read inside; any other is covered whole.
				if n.ContentDocument != nil && top != "" && originOf(n.ContentDocument.DocumentURL) == top {
					walk(n.ContentDocument)
				} else {
					covers = append(covers, n.BackendNodeID)
				}
				return
			}
		}
		for _, c := range n.ShadowRoots {
			walk(c)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(doc.Root)
	w.text = strings.Join(strings.Fields(text.String()), " ")
	if len(covers)+len(secrets) > maxCovered {
		return w, nil
	}
	for i, id := range secrets {
		if s.drawnOrUnknown(ctx, id) {
			if kinds[i] == "card" {
				w.card = true
			} else {
				w.code = true
			}
		}
	}
	for _, id := range covers {
		var q struct {
			Quads [][]float64 `json:"quads"`
		}
		if err := s.c.call(ctx, s.sid, "DOM.getContentQuads", map[string]any{"backendNodeId": id}, &q); err != nil {
			// A node with no box isn't drawn (display: none, or outside the
			// rendered tree): nothing of it shows. Any other failure is a
			// node that can't be measured.
			if drawn, err := s.drawn(ctx, id); err != nil || drawn {
				return w, nil
			}
			continue
		}
		for _, quad := range q.Quads {
			b, ok := browser.BoxOfQuad(quad)
			if !ok {
				return w, nil
			}
			w.boxes = append(w.boxes, b)
		}
	}
	w.measured = true
	return w, nil
}

// drawnOrUnknown says a node has a box (CDP's own measure, which the page
// can't redefine), or might: it's false only for a node CDP finds no box for
// and that has no client rects either.
func (s *session) drawnOrUnknown(ctx context.Context, backendNodeID int) bool {
	var q struct {
		Quads [][]float64 `json:"quads"`
	}
	if err := s.c.call(ctx, s.sid, "DOM.getContentQuads", map[string]any{"backendNodeId": backendNodeID}, &q); err == nil {
		return len(q.Quads) > 0
	}
	drawn, err := s.drawn(ctx, backendNodeID)
	return err != nil || drawn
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
