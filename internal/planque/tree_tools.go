package planque

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// The structured read's tools, one set for both drivers (the owner's Chrome
// and the hosted browser): browse_open gives the tree beside its page,
// browse_read reads a tree (text: true for the plain text), browse_find
// finds nodes, and browse_view runs a view act on a node of the latest tree
// read. A taf sees the same tools and arguments whichever browser its grant
// runs in.

// keptTree is a grant's latest structured read: the read a view act names,
// and its tree, which planque checks the act against before anything goes
// out (browser.CheckView) and whose target the page must still hold.
type keptTree struct {
	ReadID string         `json:"read_id"`
	URL    string         `json:"url"`
	Tree   []browser.Node `json:"tree"`
	At     time.Time      `json:"at"`
}

func skTree(g *Grant) string { return "TREE#" + g.ID }

// keepTree keeps p as the grant's latest structured read. A find names
// nodes but is no read a view act is planned from, so it's never kept.
func (s *Server) keepTree(ctx context.Context, g *Grant, p chromePage) {
	if p.ReadID == "" || p.Tree == nil {
		return
	}
	it := store.Item{PK: tenantPK(g.Tenant), SK: skTree(g), TTL: s.now().Add(latestReadKept).Unix()}
	if err := putDoc(ctx, s.KV, it, keptTree{ReadID: p.ReadID, URL: p.URL, Tree: p.Tree, At: s.now().UTC()}, store.Cond{}); err != nil {
		s.log().WarnContext(ctx, "tree read not kept", slog.String("grant", g.ID), logerr.Err(err))
	}
}

// dropTree forgets the grant's latest structured read: after an open with
// no tree, an act or a hand-over, the page may not be that read any more, so a view act
// is planned from a new one.
func (s *Server) dropTree(ctx context.Context, g *Grant) {
	if _, _, err := s.KV.Delete(ctx, tenantPK(g.Tenant), skTree(g)); err != nil {
		s.log().WarnContext(ctx, "tree read not dropped", slog.String("grant", g.ID), logerr.Err(err))
	}
}

// latestTree is the grant's latest structured read, or nil.
func (s *Server) latestTree(ctx context.Context, g *Grant) (*keptTree, error) {
	var k keptTree
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skTree(g), &k); errors.Is(err, errNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return &k, nil
}

// treeArgsRefusal says why a's structured-read arguments aren't tool's, or
// "": each goes only with its own tool, and is of its shape, before any
// browser opens.
func treeArgsRefusal(tool string, a browserArgs) string {
	readArgs := a.From != "" || a.FromPrint != "" || a.MaxElements != 0
	switch {
	case readArgs && tool != browseRead, a.Text && tool != browseRead:
		return "from, from_print, max_elements and text go with " + browseRead
	case a.Query != "" && tool != browseFind:
		return "query goes with " + browseFind
	case (a.Kind != "" || a.Choose != "") && tool != browseView:
		return "kind and choose go with " + browseView
	case a.Ref != "" && tool != browseRead && tool != browseView && tool != browsePay && tool != browseHand && tool != browseLook:
		return "ref isn't an argument of " + tool
	case tool == browseLook && a.Ref != "" && !browser.LookRef.MatchString(a.Ref):
		return "ref is a field, control or link of browse_open's page, such as c12"
	}
	switch tool {
	case browseRead:
		if a.Text {
			if a.Ref != "" || readArgs {
				return "text: true reads the whole page's text: it takes no ref, from or max_elements"
			}
			return ""
		}
		if a.Offset != 0 {
			return ""
		}
		switch {
		case a.Ref != "" && a.From != "":
			return "a read takes ref or from, never both"
		case a.Ref != "" && !treeRefRe.MatchString(a.Ref), a.From != "" && !treeRefRe.MatchString(a.From):
			return "a ref is one a read gave"
		case (a.From != "") != printRe.MatchString(a.FromPrint):
			return "from goes with the read's next_print, as from_print"
		case a.MaxElements < 0, a.Ref == "" && a.MaxElements > treeReadMax, a.Ref != "" && a.MaxElements > treeSubtreeMax:
			return "max_elements is at most 400 for a page, 1,000 for a subtree"
		}
	case browseFind:
		if a.Query == "" || len([]rune(a.Query)) > findQueryMax {
			return "a query is 1 to 200 characters"
		}
	case browseView:
		switch {
		case a.Read == "":
			return "a view act names the read its ref comes from"
		case !treeRefRe.MatchString(a.Ref):
			return "a view act's ref is one a read gave"
		case a.Kind != browser.ViewLink && a.Kind != browser.ViewSelect && a.Kind != browser.ViewCheck && a.Kind != browser.ViewPage:
			return "kind is link, select, check or page, as the node's act says"
		case len([]rune(a.Choose)) > 300:
			return "choose is an option's name, at most 300 characters"
		}
	}
	return ""
}

// treeRead says browse_read reads a tree: not text: true, and not a paged
// text read (offset, the owner's Chrome's).
func treeRead(tool string, a browserArgs) bool {
	return tool == browseRead && !a.Text && a.Offset == 0
}

// viewPlan is a view act's check against the grant's latest structured
// read, before any browser opens: the read it names is that one, of the
// same page, and the act passes planque's guard on it (browser.CheckView).
// It gives the node the act targets, and the ref to read again in the call
// (the item around the target, else the target), so the page is checked
// to still hold it with its context.
func (s *Server) viewPlan(ctx context.Context, g *Grant, a browserArgs, sites []string) (target browser.Node, anchor string, code, why string) {
	kept, err := s.latestTree(ctx, g)
	if err != nil {
		return browser.Node{}, "", CodeRecordUnavailable, "planque could not read this connection's latest read"
	}
	if kept == nil || kept.ReadID != a.Read {
		return browser.Node{}, "", browser.CodePageChanged, "a view act is planned from the latest structured read, and that isn't " + a.Read + ": read the page again"
	}
	if code, why := browser.CheckView(kept.Tree, a.Ref, a.Kind, a.Choose, sites); code != "" {
		return browser.Node{}, "", code, why
	}
	path := browser.PathTo(kept.Tree, a.Ref)
	target, anchor = path[len(path)-1], a.Ref
	for i := len(path) - 2; i >= 0; i-- {
		if browser.ItemRole(path[i].Role) {
			anchor = path[i].Ref
			break
		}
	}
	return target, anchor, "", ""
}

// sameTarget says the page read again in the call still holds the view
// act's target as the taf read it: the same role, name, act and address.
func sameTarget(read chromePage, target browser.Node) bool {
	n := browser.NodeAt(read.Tree, target.Ref)
	return n != nil && n.Role == target.Role && n.Name == target.Name && n.Act == target.Act && n.URL == target.URL
}

// treeResult is a structured read's answer to the taf: a read's tree and
// where the next one goes on from, a view act's read after it (in_address
// false when the address didn't change), or find's matches.
func treeResult(site string, p chromePage) map[string]any {
	if p.Matches != nil {
		return sayWaiting(map[string]any{"site": site, "read_id": p.ReadID, "matches": p.Matches}, p.Page)
	}
	v := map[string]any{"site": site, "read_id": p.ReadID, "url": p.URL, "title": p.Title, "tree": p.Tree}
	if p.More {
		v["more"], v["next_ref"], v["next_print"] = true, p.NextRef, p.NextPrint
	}
	if p.InAddress != nil {
		v["in_address"] = *p.InAddress
	}
	return sayWaiting(v, p.Page)
}

// waitingWords are what an agent is told of a page that still waited for
// something it had asked for when it was read.
const waitingWords = "The page was still loading when it was read, so it may not be whole. Another read shows what came since."

// shortWords are what an agent is told of a page whose own request to its
// site was held.
const shortWords = "This page asked its site for more by itself, and that wasn't sent, since something was done on the site before. It may not be whole, and reading it again changes nothing."

// sayWaiting is a page's answer, which says so where the page may not be
// whole (browser.Page.Waiting and Short).
func sayWaiting(v map[string]any, page browser.Page) map[string]any {
	if page.Waiting {
		v["loading"] = waitingWords
	}
	if page.Short {
		v["not_asked"] = shortWords
	}
	return v
}

// treeTail is a read's tree as browse_open gives it beside its page.
func treeTail(p chromePage) map[string]any {
	v := treeResult("", p)
	delete(v, "site")
	delete(v, "loading") // said once, beside both
	delete(v, "not_asked")
	return v
}

// treeFailed is a structured step's refusal in words: the reader's code,
// with planque's detail when it gave one. A consent wall is always said in
// planque's own words, with the banner's name in the fence: the owner's
// Chrome answers it with a detail of its own, which isn't planque's.
func treeFailed(err error, chrome bool) map[string]any {
	var r *chromeRefusal
	if errors.As(err, &r) && r.Detail != "" && r.Code != browser.CodeConsentWall {
		return browserRefusal(r.Code, r.Detail, false)
	}
	if chrome {
		return chromeFailed(err, 0)
	}
	if errors.As(err, &r) {
		why, ok := treeWhy[r.Code]
		if !ok {
			why = "the hosted browser refused the step (" + r.Code + ")"
		}
		if r.Code == browser.CodeConsentWall {
			return notRouted(browserRefusal(r.Code, consentWallWhy(r.Wall), false))
		}
		return browserRefusal(r.Code, why, false)
	}
	return browserRefusal(browser.CodeBrowserDown, "the hosted browser didn't answer the structured read", false)
}

// treeWhy are the structured read's refusals in words, as both readers
// name them.
var treeWhy = map[string]string{
	browser.CodePageChanged:    "the page changed since the read the step names: read it again",
	browser.CodeNotAView:       "that control isn't one a view act may use",
	browser.CodeRefusedWrd:     "the control, or the item around it, is a send, a sign-in or a purchase",
	browser.CodeOffSite:        "the act would leave the connection's sites",
	browser.CodeSentData:       "the page tried to send data during the act, so it was stopped; nothing was sent",
	browser.CodeFormKind:       "the control is in a form with a typed field, or a sign-in, address, cart or checkout form",
	browser.CodeConnectionHeld: "the act needed a new connection while the page was fenced, so it didn't run; for a link, open its address with browse_open instead",
	browser.CodeBrowserDown:    "the browser couldn't take the structured step",
	browser.CodeConsentWall:    consentWall,
}

// viewCall is a view act's plan, checked before the browser opened: the
// node it targets as the taf read it, and the ref read again in the call.
type viewCall struct {
	target browser.Node
	anchor string
}

// treeUnread says err is a reader that doesn't read trees (a worker before
// the structured read, or an extension before 0.2.28), so a plain browse_read
// falls back to the page's text.
func treeUnread(err error) bool {
	var r *chromeRefusal
	return errors.As(err, &r) && (r.Code == browser.CodeBrowserDown || r.Code == browser.CodeBadStep)
}

// treeVersion is the first extension version with the structured read.
const treeVersion = "0.2.28"

// readsTrees says the run's Chrome has the structured read, by the version
// it paired with: an older one is asked only what it knows.
func (c *chromeSession) readsTrees() bool { return versionAtLeast(c.version, treeVersion) }

// versionAtLeast compares dotted versions number by number; a missing part
// is 0, and a version that isn't one is never at least anything.
func versionAtLeast(v, min string) bool {
	if !chromeVersionShape.MatchString(v) {
		return false
	}
	a, b := strings.Split(v, "."), strings.Split(min, ".")
	for i := 0; i < len(a) || i < len(b); i++ {
		x, y := 0, 0
		if i < len(a) {
			x, _ = strconv.Atoi(a[i])
		}
		if i < len(b) {
			y, _ = strconv.Atoi(b[i])
		}
		if x != y {
			return x > y
		}
	}
	return true
}

// errNoTree is a structured step refused because the run's Chrome predates
// the structured read.
var errNoTree = &chromeRefusal{Code: browser.CodeBrowserDown, Detail: "the owner's Chrome reads pages as a tree from tafs " + treeVersion + ": update the extension"}
