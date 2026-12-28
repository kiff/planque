package planque

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/fakes"
)

// A shop's list as both readers give it: a tile (a list item) with its
// price, a sort link, and an add-to-cart button inside the tile.
const shopTree = `{"read_id":"rd_1","url":"https://shop.example/item/pen","title":"Pens","tree":[` +
	`{"ref":"e1","role":"list","name":"","children":[` +
	`{"ref":"e1.1","role":"listitem","name":"","children":[` +
	`{"ref":"e1.1.1","role":"link","name":"Blue pen","url":"https://shop.example/item/pen-blue","act":"link"},` +
	`{"ref":"e1.1t0","role":"text","name":"2,50 €"}]},` +
	`{"ref":"e1.2","role":"listitem","name":"","children":[` +
	`{"ref":"e1.2.1","role":"link","name":"Red pen","url":"https://shop.example/item/pen-red","act":"link"},` +
	`{"ref":"e1.2.2","role":"button","name":"Add to cart","act":"page"}]}]},` +
	`{"ref":"e2","role":"link","name":"Price: low to high","url":"https://shop.example/item/pen?sort=price","act":"link"}]}`

func treeEnv(t *testing.T) (*browserEnv, *Grant) {
	t.Helper()
	e := newBrowserEnv(t)
	e.b.Tree = json.RawMessage(shopTree)
	e.b.Matches = json.RawMessage(`{"read_id":"rd_f","matches":[{"ref":"e2","role":"link","name":"Price: low to high"}]}`)
	e.b.ViewAnswer = json.RawMessage(`{"read_id":"rd_2","url":"https://shop.example/item/pen?sort=price","title":"Pens","tree":[],"in_address":true}`)
	return e, e.connect()
}

// One set of tools on the hosted browser: browse_open gives the tree beside
// its page, browse_read reads a tree (or the text with text: true),
// browse_find finds nodes, and browse_view acts on the latest tree read,
// re-reading the target's item in the same call first.
func TestTheStructuredReadsToolsOnTheHostedBrowser(t *testing.T) {
	e, g := treeEnv(t)
	out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != "" || !strings.Contains(out, `"tree"`) || !strings.Contains(out, `"rd_1"`) || !strings.Contains(out, `"page"`) {
		t.Fatalf("open: %s", out)
	}
	out, sc = e.call(g, browseRead, map[string]any{"url": fakes.ShopItem})
	if code(sc) != "" || !strings.Contains(out, `"read_id": "rd_1"`) || !strings.Contains(out, "Blue pen") || strings.Contains(out, `"text": "`) {
		t.Fatalf("read: %s", out)
	}
	out, sc = e.call(g, browseRead, map[string]any{"url": fakes.ShopItem, "text": true})
	if code(sc) != "" || !strings.Contains(out, `"text": "`) || strings.Contains(out, `"tree"`) {
		t.Fatalf("text read: %s", out)
	}
	out, sc = e.call(g, browseFind, map[string]any{"url": fakes.ShopItem, "query": "link price"})
	if code(sc) != "" || !strings.Contains(out, `"matches"`) || !strings.Contains(out, "Price: low to high") {
		t.Fatalf("find: %s", out)
	}
	asked := len(e.b.TreeAsked)
	out, sc = e.call(g, browseView, map[string]any{"url": fakes.ShopItem, "read": "rd_1", "ref": "e1.1.1", "kind": "link"})
	if code(sc) != "" || !strings.Contains(out, `"in_address": true`) || !strings.Contains(out, `"rd_2"`) {
		t.Fatalf("view: %s", out)
	}
	// The target's item was read again in the call, then the act named that read.
	if got := e.b.TreeAsked[asked:]; len(got) != 1 || got[0].Ref != "e1.1" {
		t.Fatalf("the view's read: %+v", got)
	}
	if len(e.b.Views) != 1 || e.b.Views[0].ReadID != "rd_1" || e.b.Views[0].Ref != "e1.1.1" || e.b.Views[0].Kind != "link" {
		t.Fatalf("the view act: %+v", e.b.Views)
	}
	// The read after the act is the latest now: the old one is page_changed.
	if _, sc := e.call(g, browseView, map[string]any{"url": fakes.ShopItem, "read": "rd_1", "ref": "e2", "kind": "link"}); code(sc) != browser.CodePageChanged {
		t.Fatalf("a view on the read before the act: %v", sc)
	}
}

// A view act is checked against the latest tree read before any browser
// opens: a read that isn't the latest, a control of another kind, a
// refused word in the control or its item, and a link off the sites are
// each refused with nothing started.
func TestAViewActIsRefusedBeforeTheBrowserOpens(t *testing.T) {
	e, g := treeEnv(t)
	if _, sc := e.call(g, browseView, map[string]any{"url": fakes.ShopItem, "read": "rd_1", "ref": "e2", "kind": "link"}); code(sc) != browser.CodePageChanged {
		t.Fatalf("no read yet: %v", sc)
	}
	if out, sc := e.call(g, browseRead, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("read: %s", out)
	}
	sessions := e.b.Sessions
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"read": "rd_0", "ref": "e2", "kind": "link"}, browser.CodePageChanged},
		{map[string]any{"read": "rd_1", "ref": "e9", "kind": "link"}, browser.CodePageChanged},
		{map[string]any{"read": "rd_1", "ref": "e2", "kind": "page"}, browser.CodeNotAView},
		{map[string]any{"read": "rd_1", "ref": "e1.2.2", "kind": "page"}, browser.CodeRefusedWrd},
		{map[string]any{"read": "rd_1", "ref": "e1.2.1", "kind": "link"}, browser.CodeRefusedWrd},
		{map[string]any{"read": "rd_1", "ref": "e2", "kind": "link", "choose": "x"}, browser.CodeNotAView},
		{map[string]any{"read": "rd_1", "ref": "e2", "kind": "click"}, CodeBadArguments},
		{map[string]any{"read": "", "ref": "e2", "kind": "link"}, CodeBadArguments},
		{map[string]any{"read": "rd_1", "ref": "#x", "kind": "link"}, CodeBadArguments},
	} {
		c.args["url"] = fakes.ShopItem
		if out, sc := e.call(g, browseView, c.args); code(sc) != c.want {
			t.Errorf("%v: %s, want %s", c.args, out, c.want)
		}
	}
	if e.b.Sessions != sessions || len(e.b.Views) != 0 {
		t.Fatalf("a refused view act started a browser (%d → %d) or was sent: %+v", sessions, e.b.Sessions, e.b.Views)
	}
}

// A page whose node changed under the ref since the taf's read is
// page_changed, with nothing sent: the item read again in the call must
// still hold the target as it was read.
func TestAViewActOnANodeThatChangedIsRefused(t *testing.T) {
	e, g := treeEnv(t)
	if out, sc := e.call(g, browseRead, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("read: %s", out)
	}
	e.b.Tree = json.RawMessage(strings.Replace(shopTree, "Blue pen", "Red pen", 1))
	if out, sc := e.call(g, browseView, map[string]any{"url": fakes.ShopItem, "read": "rd_1", "ref": "e1.1.1", "kind": "link"}); code(sc) != browser.CodePageChanged {
		t.Fatalf("changed: %s", out)
	}
	if len(e.b.Views) != 0 {
		t.Fatalf("sent: %+v", e.b.Views)
	}
}

// A worker before the structured read still opens and reads: the open has
// no tree, a plain read is the text, and a read of a part, a find or a view
// act is the browser being unavailable.
func TestAnOlderWorkerStillOpensAndReadsText(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if code(sc) != "" || strings.Contains(out, `"tree"`) {
		t.Fatalf("open: %s", out)
	}
	out, sc = e.call(g, browseRead, map[string]any{"url": fakes.ShopItem})
	if code(sc) != "" || !strings.Contains(out, `"text": "`) {
		t.Fatalf("read: %s", out)
	}
	if _, sc := e.call(g, browseRead, map[string]any{"url": fakes.ShopItem, "ref": "e1"}); code(sc) != browser.CodeBrowserDown {
		t.Fatalf("a subtree read: %v", sc)
	}
	if _, sc := e.call(g, browseFind, map[string]any{"url": fakes.ShopItem, "query": "link price"}); code(sc) != browser.CodeBrowserDown {
		t.Fatalf("find: %v", sc)
	}
}

// Each structured argument goes only with its own tool, and is of its
// shape, before any browser opens.
func TestTheStructuredArgumentsAreCheckedFirst(t *testing.T) {
	for _, c := range []struct {
		tool string
		a    browserArgs
		ok   bool
	}{
		{browseRead, browserArgs{}, true},
		{browseRead, browserArgs{Ref: "e1.2"}, true},
		{browseRead, browserArgs{From: "e1.3", FromPrint: "0a1b2c3d", MaxElements: 400}, true},
		{browseRead, browserArgs{Ref: "e1", MaxElements: 1000}, true},
		{browseRead, browserArgs{Text: true}, true},
		{browseRead, browserArgs{Text: true, Ref: "e1"}, false},
		{browseRead, browserArgs{Ref: "e1", From: "e2", FromPrint: "0a1b2c3d"}, false},
		{browseRead, browserArgs{From: "e2"}, false},
		{browseRead, browserArgs{FromPrint: "0a1b2c3d"}, false},
		{browseRead, browserArgs{MaxElements: 401}, false},
		{browseRead, browserArgs{Ref: "e1", MaxElements: 1001}, false},
		{browseRead, browserArgs{Ref: "x1"}, false},
		{browseRead, browserArgs{Query: "a"}, false},
		{browseFind, browserArgs{Query: "sort price"}, true},
		{browseFind, browserArgs{}, false},
		{browseFind, browserArgs{Query: strings.Repeat("a", 201)}, false},
		{browseFind, browserArgs{Query: "a", Ref: "e1"}, false},
		{browseView, browserArgs{Read: "rd", Ref: "e1", Kind: "select", Choose: "Price"}, true},
		{browseView, browserArgs{Read: "rd", Ref: "e1", Kind: "submit"}, false},
		{browseOpen, browserArgs{Text: true}, false},
		{browseOpen, browserArgs{Kind: "link"}, false},
		{browseAct, browserArgs{Ref: "e1"}, false},
		{browsePay, browserArgs{Ref: "c2"}, true},
	} {
		if why := treeArgsRefusal(c.tool, c.a); (why == "") != c.ok {
			t.Errorf("%s %+v: %q", c.tool, c.a, why)
		}
	}
}

// The owner's Chrome is asked the structured read only from the version
// that has it.
func TestTheStructuredReadIsAskedOfAChromeThatHasIt(t *testing.T) {
	for v, want := range map[string]bool{"0.2.28": true, "0.2.29": true, "0.3": true, "1.0.0": true, "0.2.27": false, "0.2.26": false, "0.2": false, "": false, "x": false, "0.2.28.1": true, "0.2.27.9": false} {
		if got := (&chromeSession{version: v}).readsTrees(); got != want {
			t.Errorf("%q: %v", v, got)
		}
	}
}

// The owner's words name the two new tools, in every language: find opens
// pages, and a view act sorts, filters and pages lists, never a send.
func TestTheOwnersWordsNameFindAndViewActs(t *testing.T) {
	e := newBrowserEnv(t)
	st, out := e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}}, "tools": []map[string]any{{"tool": browseFind}, {"tool": browseView}}})
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	text := out["text"].(string)
	for _, want := range []string{"• Find on a page: opens pages", "• Sort, filter and page lists: sorts, filters and pages lists on these sites; never signs in, buys or sends what you typed"} {
		if !strings.Contains(text, want) {
			t.Errorf("the owner's text lacks %q:\n%s", want, text)
		}
	}
}

// An act, or an open with no tree, forgets the latest tree read: a view act
// after either is planned from a new read (page_changed before anything
// opens).
func TestAnActOrAnOpenWithNoTreeForgetsTheLatestRead(t *testing.T) {
	e, g := treeEnv(t)
	if out, sc := e.call(g, browseRead, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("read: %s", out)
	}
	tree := e.b.Tree
	e.b.Tree = json.RawMessage(`{"error":"page_unresponsive"}`)
	if out, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); code(sc) != "" || strings.Contains(out, `"tree"`) {
		t.Fatalf("open with no tree: %s", out)
	}
	e.b.Tree = tree
	sessions := e.b.Sessions
	if _, sc := e.call(g, browseView, map[string]any{"url": fakes.ShopItem, "read": "rd_1", "ref": "e2", "kind": "link"}); code(sc) != browser.CodePageChanged || e.b.Sessions != sessions {
		t.Fatalf("a view after an open with no tree: %v (sessions %d → %d)", sc, sessions, e.b.Sessions)
	}
	if out, sc := e.call(g, browseRead, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("read again: %s", out)
	}
	if k, err := e.s.latestTree(context.Background(), g); err != nil || k == nil {
		t.Fatalf("no kept read: %v", err)
	}
	e.call(g, browseAct, map[string]any{"url": fakes.ShopItem, "steps": []map[string]any{}})
	if k, _ := e.s.latestTree(context.Background(), g); k != nil {
		t.Fatalf("an act kept the read: %+v", k.ReadID)
	}
}

// A hand-over can move the page too: it forgets the latest tree read.
func TestAHandOverForgetsTheLatestRead(t *testing.T) {
	e, g := newHandEnv(t)
	e.b.Tree = json.RawMessage(shopTree)
	if out, sc := e.call(g, browseRead, map[string]any{"url": fakes.ShopItem}); code(sc) != "" {
		t.Fatalf("read: %s", out)
	}
	if k, err := e.s.latestTree(context.Background(), g); err != nil || k == nil {
		t.Fatalf("no kept read: %v", err)
	}
	e.call(g, browseHand, map[string]any{"url": fakes.ShopItem, "words": "Sign in, please"})
	if k, _ := e.s.latestTree(context.Background(), g); k != nil {
		t.Fatalf("a hand-over kept the read: %+v", k.ReadID)
	}
}

// A page that was still loading when it was read says so, on every answer that
// carries it and in the text that an agent gets: what isn't on it is never
// told as if it weren't there. A page read whole says nothing of it.
func TestAPageReadWhileItWasStillLoadingSaysSo(t *testing.T) {
	saysOnce(t, "waiting", waitingWords, func(p *browser.Page) { p.Waiting = true })
}

// A page whose own request to its site was held is said to be short, once, in
// each answer that shows it.
func TestAPageThatLacksWhatItAskedForSaysSo(t *testing.T) {
	saysOnce(t, "short", shortWords, func(p *browser.Page) { p.Short = true })
}

// saysOnce: each tool that answers a page says words once where the worker
// marked it with key, and never where it didn't.
func saysOnce(t *testing.T, key, words string, set func(*browser.Page)) {
	t.Helper()
	mark := func(raw json.RawMessage) json.RawMessage {
		return json.RawMessage(strings.Replace(string(raw), `{`, `{"`+key+`":true,`, 1))
	}
	for _, late := range []bool{true, false} {
		e, g := treeEnv(t)
		page := e.b.PageOf(fakes.ShopItem)
		page.Product = nil
		if late {
			set(&page)
			e.b.Tree, e.b.Matches, e.b.ViewAnswer = mark(e.b.Tree), mark(e.b.Matches), mark(e.b.ViewAnswer)
		}
		e.b.Pages = map[string]browser.Page{fakes.ShopItem: page}
		for _, tc := range []struct {
			name, tool string
			args       map[string]any
		}{
			{"an open", browseOpen, map[string]any{}},
			{"a read", browseRead, map[string]any{}},
			{"a read of its text", browseRead, map[string]any{"text": true}},
			{"a find", browseFind, map[string]any{"query": "price"}},
			{"a checkout that isn't there", browseCheckout, map[string]any{}},
			{"a view", browseView, map[string]any{"read": "rd_1", "ref": "e1.1.1", "kind": "link"}},
		} {
			tc.args["url"] = fakes.ShopItem
			if tc.tool == browseView {
				e.call(g, browseRead, map[string]any{"url": fakes.ShopItem})
			}
			out, sc := e.call(g, tc.tool, tc.args)
			want := 0
			if late {
				want = 1
			}
			if got := strings.Count(out, words); got != want || strings.Contains(out, `"`+key+`"`) {
				t.Errorf("%s, late %v: said %d times, want %d: %s %v", tc.name, late, got, want, out, code(sc))
			}
		}
		out, sc := e.call(g, browseAct, map[string]any{"url": fakes.ShopItem, "read": e.b.ReadOf(fakes.ShopItem), "steps": []map[string]any{{"fill": "qty", "value": "2", "label": "Quantity"}}})
		if sc["steps_run"] == nil || strings.Contains(out, words) != late {
			t.Errorf("a step, late %v: %s", late, out)
		}
		e.s.Product = true
		g, _, _ = e.connectTools(browseOpen, browseProduct)
		if out, _ := e.call(g, browseProduct, map[string]any{"url": fakes.ShopItem}); !strings.Contains(out, browser.CodeNoProduct) || strings.Contains(out, words) != late {
			t.Errorf("a product that isn't there, late %v: %s", late, out)
		}
	}
}
