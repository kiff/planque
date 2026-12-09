package planque

import (
	"context"
	"net/url"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/permit"
)

// rebound is an approved call's re-bind: the read its steps were built on,
// and the read they ran on.
type rebound struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// approvedRebind moves an approved call's steps onto the owner's Chrome's
// page as it reads now, when the read they name isn't that page's
// (browseAct). The yes covers what the held call showed the owner: the
// site, each step's field or control (its words and kind), the text typed
// and whether it submits. The read id only pinned that to the page, and a
// page that moves (tiles, carousels) re-reads under a new id while the
// owner reads the card. So each step is put on the one part of the page it
// fits now, under all of these, else nothing runs:
//   - the permit names the owner's approval (KIFF's signed release, never
//     anything the taf sends);
//   - the read the steps name was shown to the taf, and is kept;
//   - the page is at the same origin and path as that read (query and hash
//     may differ);
//   - the page takes no payment if that read didn't;
//   - each step fits one part of the page only, of the same kind, with the
//     same words, submits and link host, that a step is allowed on at all
//     (browser.Rebind: never a password, card or code field);
//   - the text and submits are the approved call's own, unchanged.
//
// A call KIFF allowed without the owner's yes, or whose read is still the
// page's, is left as it is, and the hosted browser is never re-bound. The
// approved call is one operation: run or refused once, never sent again.
func (s *Server) approvedRebind(ctx context.Context, g *Grant, p permit.Permit, sess browser.Session, a *browserArgs, page browser.Page) (*rebound, string, string) {
	if p.Approval == "" || len(a.Steps) == 0 || !chromeSess(sess) {
		return nil, "", ""
	}
	now := browser.Read(page)
	if a.Read == now && !a.unshown {
		return nil, "", ""
	}
	gone := func(why string) (*rebound, string, string) {
		return nil, browser.CodeApprovedStepGone, why
	}
	latest, err := s.latestChromeRead(ctx, g)
	if err != nil {
		return nil, CodeRecordUnavailable, "planque could not read this connection's earlier reads"
	}
	from := a.Read
	if from == "" {
		// Set aside as not the last shown (chrome_call.go): the read the call
		// named, re-bound only if it was shown with its refs and is kept.
		from = a.named
	}
	snap := shownSnap(latest, from)
	if snap == nil {
		return gone("the page changed since the owner approved this, and the page they approved it on isn't kept any more: nothing was done")
	}
	if !sameOriginPath(snap.URL, page.URL) {
		return gone("the tab isn't on the page the owner approved this on any more: nothing was done")
	}
	if pagePays(page) && !snap.Pays {
		return gone("the page takes a payment now, and didn't when the owner approved this: nothing was done")
	}
	kinds := map[string]string{}
	for _, part := range snap.Parts {
		kinds[part.Ref] = part.Kind
	}
	steps, code, why := browser.Rebind(page, a.Steps, func(ref string) string { return kinds[ref] })
	if code != "" {
		return nil, code, why
	}
	a.Steps, a.Read, a.unshown, a.named = steps, now, false, ""
	return &rebound{From: from, To: now}, "", ""
}

// sameOriginPath says a and b have the same scheme, host and path.
func sameOriginPath(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	if err1 != nil || err2 != nil || ua.Host == "" {
		return false
	}
	return ua.Scheme == ub.Scheme && ua.Host == ub.Host && ua.EscapedPath() == ub.EscapedPath()
}
