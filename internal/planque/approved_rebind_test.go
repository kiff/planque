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
