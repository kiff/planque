package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// movedPage is a search page whose tiles moved n times: the search box and
// its button keep their words, under new refs and a new read. extra changes
// the page.
func movedPage(n int, extra map[string]any) map[string]any {
	p := shopPage(fmt.Sprintf("rd_m%d", n), map[string]any{"url": "https://shop.example/s?tile=" + fmt.Sprint(n),
		"fields":   []any{map[string]any{"ref": fmt.Sprintf("f%d", 10+n), "label": "Search", "kind": "search"}},
		"controls": []any{map[string]any{"ref": fmt.Sprintf("c%d", 10+n), "label": "Go", "submits": true}},
		"links":    []any{}})
	for k, v := range extra {
		p[k] = v
	}
	return p
}

type rebindRig struct {
	c    *chromeRig
	g    *Grant
	page map[string]any
	acts []map[string]any
	// read is the read the owner approved the search on.
	read string
}

func newRebindRig(t *testing.T) *rebindRig {
	r := &rebindRig{c: newChromeRig(t), page: movedPage(1, nil)}
	r.g = r.c.grant(t, browseOpen, browseRead, browseAct)
	r.c.answer = func(step map[string]any) (bool, map[string]any, string) {
		if step["op"] == "act" {
			r.acts = append(r.acts, step)
		}
		return true, r.page, ""
	}
	r.c.online(t)
	r.c.call(r.g, browseOpen, map[string]any{"url": "https://shop.example/"})
	r.read = latestOf(t, r.c, r.g).Read
	return r
}

// The approved search, built on read 1: fill the search box and press Go.
func (r *rebindRig) approvedSearch() map[string]any {
	return map[string]any{"url": "https://shop.example/s?tile=1", "read": r.read, "steps": []any{
		map[string]any{"fill": "f11", "value": "lamp", "label": "Search"},
		map[string]any{"click": "c11", "label": "Go", "submits": true}}}
}

func (r *rebindRig) sent() string { b, _ := json.Marshal(r.acts); return string(b) }

// Invariant: a call the owner approved runs on the page as it reads when the yes lands, each step on the one part of the same kind its words fit, on the same address, and is never sent twice; the answer says which read it moved from
func TestAnApprovedCallRunsOnAPageThatMoved(t *testing.T) {
	r := newRebindRig(t)
	r.page = movedPage(2, nil)
	out, sc := r.c.callApproved(r.g, browseAct, r.approvedSearch())
	if code(sc) != "" || len(r.acts) == 0 {
		t.Fatalf("an approved search on a moved page: %s", out)
	}
	if s := r.sent(); !strings.Contains(s, "f12") || !strings.Contains(s, "c12") || strings.Contains(s, "f11") {
		t.Fatalf("not run on the page as it reads now: %s", s)
	}
	rb, _ := sc["rebound"].(map[string]any)
	now := latestOf(t, r.c, r.g).Read
	if rb["from"] != r.read || rb["to"] != now || now == r.read {
		t.Fatalf("the answer doesn't say it moved: %s", out)
	}
	g, err := r.c.s.loadGrant(context.Background(), tenant, r.g.ID)
	if err != nil || !slices.ContainsFunc(g.Events, func(e Event) bool { return strings.Contains(e.What, r.read+" → "+now) }) {
		t.Fatalf("no grant event for the move")
	}
}

// A call KIFF allowed without the owner's yes keeps the exact read.
func TestAnUnapprovedCallOnAMovedPageIsStillPageChanged(t *testing.T) {
	r := newRebindRig(t)
	r.page = movedPage(2, nil)
	out, sc := r.c.call(r.g, browseAct, r.approvedSearch())
	if code(sc) != browser.CodePageChanged || len(r.acts) != 0 {
		t.Fatalf("an unapproved act on a moved page: %s (sent %s)", out, r.sent())
	}
}

// Invariant: an approved fill whose words now name a password field is refused, and nothing is typed; so is one on a page that now takes a payment, at another path, two parts that fit, or a read never shown with its refs
func TestAnApprovedCallThatCantBeFoundAgainRunsNothing(t *testing.T) {
	for name, page := range map[string]map[string]any{
		"password": movedPage(2, map[string]any{"fields": []any{map[string]any{"ref": "f12", "label": "Search", "kind": "password"}}}),
		"pays":     movedPage(2, map[string]any{"checkout": map[string]any{"lines": []any{map[string]any{"name": "Lamp", "price": "10.00"}}, "total": "10.00", "currency": "EUR"}}),
		"path":     movedPage(2, map[string]any{"url": "https://shop.example/account"}),
		"two":      movedPage(2, map[string]any{"fields": []any{map[string]any{"ref": "f12", "label": "Search", "kind": "search"}, map[string]any{"ref": "f13", "label": "Search", "kind": "search"}}}),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRebindRig(t)
			r.page = page
			out, sc := r.c.callApproved(r.g, browseAct, r.approvedSearch())
			if code(sc) != browser.CodeApprovedStepGone || len(r.acts) != 0 {
				t.Fatalf("%s: %s (sent %s)", name, out, r.sent())
			}
		})
	}
	// Where the check named is the only thing that refuses: the step is a
	// plain fill, which any field of its kind takes, on a page that
	// otherwise fits.
	fillOnly := func(r *rebindRig) map[string]any {
		return map[string]any{"url": "https://shop.example/s?tile=1", "read": r.read, "steps": []any{
			map[string]any{"fill": "f11", "value": "lamp", "label": "Search"}}}
	}
	for name, page := range map[string]map[string]any{
		// The search box is a text field now: same words, another kind.
		"kind alone": movedPage(2, map[string]any{"fields": []any{map[string]any{"ref": "f12", "label": "Search", "kind": "text"}}}),
		// The page embeds a payment provider's frame now, and a fill there
		// is no payment step of its own.
		"payment alone": movedPage(2, map[string]any{"payment_frame": true}),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRebindRig(t)
			r.page = page
			out, sc := r.c.callApproved(r.g, browseAct, fillOnly(r))
			if code(sc) != browser.CodeApprovedStepGone || len(r.acts) != 0 {
				t.Fatalf("%s: %s (sent %s)", name, out, r.sent())
			}
		})
	}
	t.Run("never shown", func(t *testing.T) {
		r := newRebindRig(t)
		r.page = movedPage(2, nil)
		r.c.call(r.g, browseRead, map[string]any{"url": "https://shop.example/s?tile=1"})
		r.page = movedPage(3, nil)
		args := r.approvedSearch()
		args["read"], args["url"] = latestOf(t, r.c, r.g).Read, "https://shop.example/s?tile=2"
		out, sc := r.c.callApproved(r.g, browseAct, args)
		if code(sc) != browser.CodeApprovedStepGone || len(r.acts) != 0 {
			t.Fatalf("a read shown without refs: %s (sent %s)", out, r.sent())
		}
	})
}

// busyPage is a page at the owner's Chrome's limits: 200 fields, 200
// controls and 200 links, each with long words and addresses. n changes its
// read.
func busyPage(n int) browser.Page {
	long := strings.Repeat("w", 200)
	p := browser.Page{URL: "https://shop.example/s", Title: "Shop"}
	for i := range 200 {
		p.Fields = append(p.Fields, browser.Field{Ref: fmt.Sprintf("f%d", i), Label: fmt.Sprintf("%s %d %d", long, i, n), Kind: "search"})
		p.Controls = append(p.Controls, browser.Control{Ref: fmt.Sprintf("c%d", i), Label: fmt.Sprintf("%s %d", long, i)})
		p.Links = append(p.Links, browser.Link{Ref: fmt.Sprintf("l%d", i), Label: long, URL: "https://shop.example/" + strings.Repeat("p", 400) + fmt.Sprint(i)})
	}
	return p
}

// Invariant: the read kept for a connection fits one store item whatever the page, the latest whole and the oldest earlier reads dropped first, so a busy page's read is never lost
func TestAKeptReadFitsOneItemOnABusyPage(t *testing.T) {
	c := newChromeRig(t)
	g := c.grant(t, browseOpen, browseAct)
	ctx := context.Background()
	var last string
	for n := range 5 {
		page := busyPage(n)
		c.s.keepChromeRead(ctx, g, page, "", "", true, nil)
		last = browser.Read(page)
	}
	r := latestOf(t, c, g)
	if r.Read != last || len(r.Parts) != 600 {
		t.Fatalf("the latest read isn't kept whole: %q, %d parts", r.Read, len(r.Parts))
	}
	if size := keptReadSize(r); size > keptReadBytes {
		t.Fatalf("kept read is %d bytes, over %d", size, keptReadBytes)
	}
	// Earlier reads keep refs and kinds alone, so all of them fit.
	if len(r.Earlier) != keptEarlier || r.Earlier[0].Parts[0].Label != "" {
		t.Fatalf("earlier reads kept: %d, first part %+v", len(r.Earlier), r.Earlier[0].Parts[0])
	}
	// Past the budget, the oldest go first and the latest stays whole.
	big := r
	big.Earlier = nil
	for i := range keptEarlier {
		big.Earlier = append(big.Earlier, chromeSnap{Read: fmt.Sprint("rd_old", i), URL: r.URL, Parts: r.Parts})
	}
	fitKept(&big)
	if size := keptReadSize(big); size > keptReadBytes || len(big.Earlier) == keptEarlier || len(big.Parts) != 600 {
		t.Fatalf("over the budget: %d bytes, %d earlier, %d parts", size, len(big.Earlier), len(big.Parts))
	}
	if len(big.Earlier) > 0 && big.Earlier[0].Read != "rd_old0" {
		t.Fatalf("the newest earlier read was dropped first: %s", big.Earlier[0].Read)
	}
}

// A link kept for the re-bind is never where a hand-over lands.
func TestAHandOverNeverMatchesAKeptLink(t *testing.T) {
	page := busyPage(0)
	prev := &chromeRead{Read: "rd", URL: page.URL, Parts: readParts(page)}
	if sameHandTarget(prev, browserArgs{Read: "rd", Ref: "l3"}, page) {
		t.Fatal("a hand-over on a link matched")
	}
	if !sameHandTarget(prev, browserArgs{Read: "rd", Ref: "c3"}, page) {
		t.Fatal("a hand-over on a control didn't match")
	}
}
