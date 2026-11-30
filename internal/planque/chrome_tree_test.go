package planque

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

func treeBody(t *testing.T, ok bool, page string) map[string]json.RawMessage {
	t.Helper()
	body := map[string]json.RawMessage{"ok": json.RawMessage("false"), "page": json.RawMessage(page)}
	if ok {
		body["ok"] = json.RawMessage("true")
	} else {
		body["error"] = json.RawMessage(page)
	}
	return body
}

// A structured answer is decoded strictly: the tree through
// browser.DecodeTree, the address and title masked, a next read kept only
// in its shape, a view act's in_address said, and find's matches as {ref,
// role, name} alone, at most 20.
func TestAStructuredAnswerIsDecodedStrictly(t *testing.T) {
	p, err := readChromeTree(treeBody(t, true, `{"read_id":"r1","url":"https://shop.example/tv?token=abc123","title":"TVs","more":true,"next_ref":"e1.4","next_print":"0a1b2c3d",
	 "tree":[{"ref":"e1","role":"list","name":"","children":[{"ref":"e1.1","role":"link","name":"TV","url":"https://shop.example/p/1","act":"link","value":"x"},{"ref":"e1.2","role":"link","name":"TV 2","url":"https://shop.example/p/2","act":"link"}]}]}`), "read_page")
	if err != nil {
		t.Fatal(err)
	}
	if p.ReadID != "r1" || strings.Contains(p.URL, "abc123") || !p.More || p.NextRef != "e1.4" || p.NextPrint != "0a1b2c3d" || p.InAddress != nil {
		t.Fatalf("the read: %+v", p)
	}
	if len(p.Tree) != 1 || len(p.Tree[0].Children) != 1 || p.Tree[0].Children[0].Ref != "e1.2" {
		t.Fatalf("the tree: %+v", p.Tree)
	}
	// A next read not of its shape isn't kept.
	p, _ = readChromeTree(treeBody(t, true, `{"read_id":"r1","url":"https://shop.example/","tree":[],"more":true,"next_ref":"../x","next_print":"zz"}`), "read_page")
	if p.More || p.NextRef != "" {
		t.Fatalf("a bad next read: %+v", p)
	}
	p, err = readChromeTree(treeBody(t, true, `{"read_id":"r2","url":"https://shop.example/tv?sort=price","tree":[],"in_address":true}`), "view")
	if err != nil || p.InAddress == nil || !*p.InAddress {
		t.Fatalf("a view act's answer: %+v %v", p, err)
	}
	var many []string
	for i := 0; i < 30; i++ {
		many = append(many, `{"ref":"e`+strings.Repeat("1", 1)+"."+string(rune('0'+i%10))+`","role":"link","name":"m","url":"https://shop.example/x","act":"link"}`)
	}
	p, err = readChromeTree(treeBody(t, true, `{"read_id":"r3","matches":[`+strings.Join(many, ",")+`]}`), "find")
	if err != nil || len(p.Matches) != findMax || p.Matches[0].URL != "" || p.Matches[0].Act != "" || p.Tree != nil {
		t.Fatalf("find: %d matches, %+v, %v", len(p.Matches), p.Matches[0], err)
	}
	for what, page := range map[string]string{
		"no read id":    `{"url":"https://shop.example/","tree":[]}`,
		"no url":        `{"read_id":"r","tree":[]}`,
		"not https":     `{"read_id":"r","url":"http://shop.example/","tree":[]}`,
		"a tree object": `{"read_id":"r","url":"https://shop.example/","tree":{}}`,
	} {
		if _, err := readChromeTree(treeBody(t, true, page), "read_page"); err == nil {
			t.Errorf("%s was taken", what)
		}
	}
	var r *chromeRefusal
	if _, err := readChromeTree(treeBody(t, false, `{"code":"page_changed","detail":"x"}`), "view"); !errors.As(err, &r) || r.Code != "page_changed" {
		t.Fatalf("a refusal: %v", err)
	}
}

// A view act goes out only from a structured read and when planque's own
// check holds; a read's arguments are checked before anything is sent. A
// session with no server would fail on any send, so each refusal here is
// one nothing was sent for.
func TestAStructuredStepIsCheckedBeforeItGoesOut(t *testing.T) {
	c := &chromeSession{sites: []string{"shop.example"}}
	ctx := context.Background()
	code := func(err error) string {
		var r *chromeRefusal
		if errors.As(err, &r) {
			return r.Code
		}
		return ""
	}
	if _, err := c.view(ctx, "e1", browser.ViewLink, ""); code(err) != browser.CodePageChanged {
		t.Fatalf("a view act with no read: %v", err)
	}
	c.treeRead = "r1"
	c.tree = []browser.Node{{Ref: "e1", Role: "link", Name: "Elsewhere", URL: "https://other.example/", Act: browser.ViewLink}, {Ref: "e2", Role: "button", Name: "Buy now", Act: browser.ViewPage}}
	for ref, want := range map[string]string{"e1": browser.CodeOffSite, "e2": browser.CodeRefusedWrd, "e9": browser.CodePageChanged} {
		kind := browser.ViewLink
		if ref == "e2" {
			kind = browser.ViewPage
		}
		if _, err := c.view(ctx, ref, kind, ""); code(err) != want {
			t.Errorf("view %s: %v, want %s", ref, err, want)
		}
	}
	for _, a := range []struct {
		ref, from, print string
		max              int
	}{
		{"e1", "e2", "0a1b2c3d", 0},
		{"../e1", "", "", 0},
		{"", "e1.3", "", 0},
		{"", "", "0a1b2c3d", 0},
		{"", "e1.3", "XYZ", 0},
		{"", "", "", treeReadMax + 1},
		{"e1", "", "", treeSubtreeMax + 1},
		{"", "", "", -1},
	} {
		if _, err := c.readPage(ctx, a.ref, a.from, a.print, a.max); code(err) != browser.CodeBadStep {
			t.Errorf("read_page %+v: %v", a, err)
		}
	}
	for _, q := range []string{"", strings.Repeat("x", findQueryMax+1)} {
		if _, err := c.find(ctx, q); code(err) != browser.CodeBadStep {
			t.Errorf("find %d characters: %v", len(q), err)
		}
	}
}

// The latest structured read is what a view act is checked against: a find
// or a refusal clears it.
func TestTheLatestReadIsTheOneAViewActUses(t *testing.T) {
	c := &chromeSession{}
	c.afterTree(chromePage{ReadID: "r1", Tree: []browser.Node{{Ref: "e1", Role: "link"}}}, nil)
	if c.treeRead != "r1" || len(c.tree) != 1 {
		t.Fatalf("a read: %q %v", c.treeRead, c.tree)
	}
	c.afterTree(chromePage{ReadID: "r2", Matches: []browser.Node{}}, nil)
	if c.treeRead != "" || c.tree != nil {
		t.Fatalf("after a find: %q %v", c.treeRead, c.tree)
	}
	c.afterTree(chromePage{ReadID: "r3", Tree: []browser.Node{}}, nil)
	c.afterTree(chromePage{}, &chromeRefusal{Code: "page_changed"})
	if c.treeRead != "" {
		t.Fatal("a refusal kept the read")
	}
}

// treeWorker is a hosted worker that reports a contract, for the
// structured read's gate.
type treeWorker struct{ contract int }

func (w treeWorker) Start(context.Context, browser.Start) (browser.Session, error) {
	return nil, errors.New("unused")
}
func (w treeWorker) WorkerContract(context.Context) (int, error) { return w.contract, nil }

// treeSession is a hosted session that answers the structured read with
// fixed answers and keeps what it was asked.
type treeSession struct {
	browser.Session
	read, view json.RawMessage
	views      []browser.ViewRequest
}

func (s *treeSession) ReadPage(context.Context, browser.TreeRequest) (json.RawMessage, error) {
	return s.read, nil
}
func (s *treeSession) View(_ context.Context, v browser.ViewRequest) (json.RawMessage, error) {
	s.views = append(s.views, v)
	return s.view, nil
}

// The hosted read waits for the worker that has it: before TreeContract,
// a structured step is the browser being unavailable. A hosted view act is
// checked against the read taken in the same call, and the taf's name for
// the target must be that node's: a node that changed under the ref is
// page_changed, with nothing sent.
func TestTheHostedReadIsGatedAndAViewActCheckedOnItsRead(t *testing.T) {
	ctx := context.Background()
	sess := &treeSession{
		read: json.RawMessage(`{"read_id":"rd_1","url":"https://shop.example/tv","title":"TVs","tree":[{"ref":"e1","role":"link","name":"Price: low to high","url":"https://shop.example/tv?sort=price","act":"link"},{"ref":"e2","role":"button","name":"Buy now","act":"page"}]}`),
		view: json.RawMessage(`{"read_id":"rd_2","url":"https://shop.example/tv","title":"TVs","tree":[],"in_address":true}`),
	}
	code := func(err error) string {
		var r *chromeRefusal
		if errors.As(err, &r) {
			return r.Code
		}
		return ""
	}
	old := &Server{Browser: treeWorker{contract: browser.Contract}}
	if _, err := old.hostedTree(ctx, sess, "read_page", browser.TreeRequest{}); code(err) != browser.CodeBrowserDown {
		t.Fatalf("a read on an older worker: %v", err)
	}
	s := &Server{Browser: treeWorker{contract: browser.TreeContract}}
	read, err := s.hostedTree(ctx, sess, "read_page", browser.TreeRequest{})
	if err != nil || read.ReadID != "rd_1" || len(read.Tree) != 2 {
		t.Fatalf("the read: %+v %v", read, err)
	}
	sites := []string{"shop.example"}
	for _, c := range []struct{ ref, name, kind, want string }{
		{"e1", "Price: high to low", browser.ViewLink, browser.CodePageChanged},
		{"e2", "Buy now", browser.ViewPage, browser.CodeRefusedWrd},
		{"e9", "x", browser.ViewLink, browser.CodePageChanged},
	} {
		if _, err := s.hostedView(ctx, sess, read, c.ref, c.name, c.kind, "", sites); code(err) != c.want {
			t.Errorf("%s %q: %v, want %s", c.ref, c.name, err, c.want)
		}
	}
	if len(sess.views) != 0 {
		t.Fatalf("a refused view act was sent: %+v", sess.views)
	}
	after, err := s.hostedView(ctx, sess, read, "e1", "Price: low to high", browser.ViewLink, "", sites)
	if err != nil || after.InAddress == nil || !*after.InAddress || len(sess.views) != 1 || sess.views[0].ReadID != "rd_1" {
		t.Fatalf("the view act: %+v %v %+v", after, err, sess.views)
	}
}
