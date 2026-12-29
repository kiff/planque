package planque

import (
	"context"
	"encoding/json"
	"regexp"

	"github.com/kiff/planque/internal/browser"
)

// The structured read in the owner's Chrome (0.2.27; tafs docs/chrome.md,
// "The structured read"): read_page and find read the page as a tree, and a
// view act (op "view") opens a link, sorts, filters or pages a list, checked
// by planque against the latest read before it goes out and by the
// extension on the page itself.

// treeOps are the structured read's steps.
var treeOps = map[string]bool{"read_page": true, "find": true, "view": true}

// treeRefRe is a node's ref as both readers make it (its path, and a text
// run's place): what planque sends back as ref or from.
var treeRefRe = regexp.MustCompile(`^e([0-9]+(\.[0-9]+)*)?(t[0-9]+)?$`)

// printRe is a read's next_print: FNV-1a, 32 bits, 8 lower-case hex digits.
var printRe = regexp.MustCompile(`^[0-9a-f]{8}$`)

// The structured read's limits: a read's elements by default and at most,
// and a subtree's at most; find's matches; a query's characters.
const (
	treeReadDefault = 200
	treeReadMax     = 400
	treeSubtreeMax  = 1000
	findMax         = 20
	findQueryMax    = 200
)

// readPage reads the page as a tree: the main content, a subtree (ref), or
// on from a read's next_ref and next_print (from, fromPrint), never both;
// max is the most elements (0, the default). What it sends is checked
// first: a ref of the readers' shape, a print of its shape, a number
// within the limits.
func (c *chromeSession) readPage(ctx context.Context, ref, from, fromPrint string, max int) (chromePage, error) {
	switch {
	case ref != "" && from != "":
		return chromePage{}, &chromeRefusal{Code: browser.CodeBadStep, Detail: "a read takes ref or from, never both"}
	case ref != "" && !treeRefRe.MatchString(ref), from != "" && !treeRefRe.MatchString(from):
		return chromePage{}, &chromeRefusal{Code: browser.CodeBadStep, Detail: "a ref is one a read gave"}
	case (from != "") != printRe.MatchString(fromPrint):
		return chromePage{}, &chromeRefusal{Code: browser.CodeBadStep, Detail: "from goes with the read's next_print"}
	case max < 0, ref == "" && max > treeReadMax, ref != "" && max > treeSubtreeMax:
		return chromePage{}, &chromeRefusal{Code: browser.CodeBadStep, Detail: "max_elements is past the read's limit"}
	}
	return c.stepPage(ctx, chromeStep{Op: "read_page", Ref: ref, From: from, FromPrint: fromPrint, MaxElements: max})
}

// find asks the page for the nodes a query names: a role word and the
// page's own words.
func (c *chromeSession) find(ctx context.Context, query string) (chromePage, error) {
	if query == "" || len([]rune(query)) > findQueryMax {
		return chromePage{}, &chromeRefusal{Code: browser.CodeBadStep, Detail: "a query is 1 to 200 characters"}
	}
	return c.stepPage(ctx, chromeStep{Op: "find", Query: query})
}

// view runs a view act on a node of the latest read, after planque's own
// check (browser.CheckView): nothing is sent when it fails.
func (c *chromeSession) view(ctx context.Context, ref, kind, choose string) (chromePage, error) {
	if c.treeRead == "" {
		return chromePage{}, &chromeRefusal{Code: browser.CodePageChanged, Detail: "a view act is planned from a structured read: read the page first"}
	}
	if code, why := browser.CheckView(c.tree, ref, kind, choose, c.sites); code != "" {
		return chromePage{}, &chromeRefusal{Code: code, Detail: why}
	}
	return c.stepPage(ctx, chromeStep{Op: "view", ReadID: c.treeRead, View: &chromeViewStep{Ref: ref, Kind: kind, Choose: choose}})
}

// afterTree keeps the latest structured read, which a view act is checked
// against: a read's tree, or nothing after a find (which names nodes, but a
// view act is planned from a read) or a refusal.
func (c *chromeSession) afterTree(p chromePage, err error) {
	c.after(p, err)
	if err != nil || p.Tree == nil {
		c.treeRead, c.tree = "", nil
		return
	}
	c.treeRead, c.tree = p.ReadID, p.Tree
}

// readChromeTree is a structured step's signed answer: the read (with its
// tree decoded strictly, browser.DecodeTree), or find's matches, or its
// refusal. A view act's answer is the read after it, saying whether the
// address changed.
func readChromeTree(body map[string]json.RawMessage, op string) (chromePage, error) {
	var ok bool
	_ = json.Unmarshal(body["ok"], &ok)
	if !ok {
		return readChromeResult(body)
	}
	return treeAnswer(body["page"], op, browser.AnswerURL)
}

// treeAnswer is a structured read's answer as both readers give it (the
// extension's page, the hosted worker's answer): the read, with its tree
// decoded strictly, find's matches, or a view act's read after it. A
// reader's own refusal ({error}) comes back as one, its code kept when it's
// of a code's shape.
func treeAnswer(raw json.RawMessage, op string, address func(string) string) (chromePage, error) {
	var refused struct {
		Error string `json:"error"`
		Wall  string `json:"wall"`
	}
	if json.Unmarshal(raw, &refused) == nil && refused.Error != "" {
		code := refused.Error
		if !chromeCodeRe.MatchString(code) {
			code = browser.CodeBrowserDown
		}
		r := &chromeRefusal{Code: code}
		if code == browser.CodeConsentWall {
			r.Wall = browser.WallName(refused.Wall)
		}
		return chromePage{}, r
	}
	var a struct {
		ReadID    string          `json:"read_id"`
		URL       string          `json:"url"`
		Title     string          `json:"title"`
		Tree      json.RawMessage `json:"tree"`
		More      bool            `json:"more"`
		NextRef   string          `json:"next_ref"`
		NextPrint string          `json:"next_print"`
		Matches   json.RawMessage `json:"matches"`
		InAddress *bool           `json:"in_address"`
		Waiting   bool            `json:"waiting"`
		Short     bool            `json:"short"`
	}
	if err := json.Unmarshal(raw, &a); err != nil || a.ReadID == "" {
		return chromePage{}, &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the Chrome's answer carried no read"}
	}
	p := chromePage{ReadID: a.ReadID}
	p.Waiting, p.Short = a.Waiting, a.Short
	if op == "find" {
		matches, err := browser.DecodeTree(a.Matches)
		if err != nil {
			return chromePage{}, &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the Chrome's find carried no matches"}
		}
		for _, m := range matches {
			if len(p.Matches) == findMax {
				break
			}
			p.Matches = append(p.Matches, browser.Node{Ref: m.Ref, Role: m.Role, Name: m.Name})
		}
		if p.Matches == nil {
			p.Matches = []browser.Node{}
		}
		return p, nil
	}
	tree, err := browser.DecodeTree(a.Tree)
	if err != nil || a.URL == "" {
		return chromePage{}, &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the Chrome's answer carried no tree"}
	}
	if tree == nil {
		tree = []browser.Node{}
	}
	p.URL, p.Title, p.Tree = address(a.URL), browser.MaskShown(a.Title, ""), tree
	if browser.MaskURL(a.URL) == "" {
		return chromePage{}, &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the Chrome's read isn't of an https page"}
	}
	if a.More && treeRefRe.MatchString(a.NextRef) && printRe.MatchString(a.NextPrint) {
		p.More, p.NextRef, p.NextPrint = true, a.NextRef, a.NextPrint
	}
	if op == "view" {
		in := a.InAddress != nil && *a.InAddress
		p.InAddress = &in
	}
	return p, nil
}

// workerHasTree says the hosted worker speaks the structured read
// (browser.TreeContract), as its last contract check read it.
func (s *Server) workerHasTree(ctx context.Context) bool {
	_, n := s.workerState(ctx)
	return n >= browser.TreeContract
}

// hostedTree runs a structured read on a hosted session: refused as the
// browser being unavailable when the worker predates the structured read
// or the session has none, and decoded as the extension's answer is
// (treeAnswer).
func (s *Server) hostedTree(ctx context.Context, sess browser.Session, op string, req browser.TreeRequest) (chromePage, error) {
	t, ok := sess.(browser.TreeReader)
	if !ok || !s.workerHasTree(ctx) {
		return chromePage{}, &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the hosted browser doesn't read pages as a tree yet: it needs its next roll"}
	}
	raw, err := t.ReadPage(ctx, req)
	if err != nil {
		return chromePage{}, err
	}
	return treeAnswer(raw, op, func(page string) string { return toldURL(ctx, page) })
}

// hostedView runs a view act on a hosted session, on the read it just
// took (planque keeps no hosted tab between calls, so a view act reads
// the page in the same call first): planque's own check against that read
// (browser.CheckView), and the name the taf gave for the target must be
// the node's, else the page changed since the taf's read.
func (s *Server) hostedView(ctx context.Context, sess browser.Session, read chromePage, ref, name, kind, choose string, sites []string) (chromePage, error) {
	t, ok := sess.(browser.TreeReader)
	if !ok || !s.workerHasTree(ctx) {
		return chromePage{}, &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the hosted browser doesn't take view acts yet: it needs its next roll"}
	}
	if code, why := browser.CheckView(read.Tree, ref, kind, choose, sites); code != "" {
		return chromePage{}, &chromeRefusal{Code: code, Detail: why}
	}
	if n := browser.NodeAt(read.Tree, ref); n == nil || n.Name != name {
		return chromePage{}, &chromeRefusal{Code: browser.CodePageChanged, Detail: "the node at that ref isn't the one the taf read: read the page again"}
	}
	raw, err := t.View(ctx, browser.ViewRequest{ReadID: read.ReadID, Ref: ref, Kind: kind, Choose: choose})
	if err != nil {
		return chromePage{}, err
	}
	return treeAnswer(raw, "view", func(page string) string { return toldURL(ctx, page) })
}
