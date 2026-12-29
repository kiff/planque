package planque

import (
	"context"
	"encoding/base64"
	"errors"

	"github.com/kiff/planque/internal/browser"
)

// browse_look: a picture of a page as it's shown, for the model, from the
// hosted browser's worker (browser.Picturer). The worker covers every
// password, card and code field and every other site's frame by painting
// over the decoded image, and takes no picture of a page that's loading or
// moving, takes a payment, asks for a code or shows a secret in its text;
// planque relays the JPEG, or the reason, and keeps nothing. Offered only
// while PLANQUE_LOOK is on, and only on a grant the owner signed with
// browser.look, which tafs cloud asks for only for an account whose AI
// consent covers pictures.

const (
	// CodeLookOff: pictures of pages are off on this planque (PLANQUE_LOOK).
	CodeLookOff = "look_off"
	// CodeLookNotConsented: the grant wasn't signed with browser.look.
	CodeLookNotConsented = "look_not_consented"
)

// lookWhy is each reason a picture isn't taken, in the taf's words.
var lookWhy = map[string]string{
	browser.LookUncovered:  "the page was still loading or moved while the picture was taken, so its covers couldn't be trusted: read the page with browse_read, or try again once it's still",
	browser.LookPayment:    "the page takes a payment, and no picture is taken of one: read it with browse_read or browse_checkout",
	browser.LookCode:       "the page asks for a one-time code, and no picture is taken of one: hand that step to the person",
	browser.LookSecretText: "the page shows a card number, an IBAN or a key in its text, which a picture can't cover: read it with browse_read, where it's masked",
	browser.LookHidden:     "the tab isn't shown in its window, and it's never brought forward for a picture: read the page with browse_read",
	browser.LookSensitive:  "the page is on a bank, payment or other sensitive site, and no picture is taken of one: read it with browse_read",
	lookTooLarge:           "the picture wouldn't fit in one answer: read the page with browse_read",
}

// lookTooLarge: the owner's Chrome couldn't make the picture small enough to
// send (chromeLookMax).
const lookTooLarge = "look_too_large"

// lookRefusal says why browse_look isn't run on g now, before any browser
// opens: "" when it may be.
func (s *Server) lookRefusal(ctx context.Context, g *Grant) (string, string) {
	switch {
	case chromeGrant(g):
		return s.chromeLookRefusal(ctx, g)
	case !s.Look:
		return CodeLookOff, "pictures of pages aren't offered now: read the page with browse_read"
	case g.Request.Browser == nil || !g.Request.Browser.Look:
		return CodeLookNotConsented, "this connection wasn't approved with pictures of pages: read the page with browse_read"
	case !s.Pictures.Yes(ctx, g.Tenant):
		// Read from tafs for the grant's own account, at each look: a yes
		// withdrawn after approval stops the next picture.
		return CodeLookNotConsented, "the account's AI consent doesn't cover pictures now: read the page with browse_read"
	}
	if _, n := s.workerState(ctx); n < browser.PictureContract {
		return browser.CodeBrowserDown, "the hosted browser doesn't take pictures yet: it needs its next roll"
	}
	return "", ""
}

// hostedLook takes the covered picture on the open session and answers it as
// an image, with the site and address beside it, or why there's none.
func hostedLook(ctx context.Context, sess browser.Session, site, url, ref string) (string, map[string]any) {
	p, ok := sess.(browser.Picturer)
	if !ok {
		return OpNotSent, browserRefusal(browser.CodeBrowserDown, "the hosted browser doesn't take pictures yet: it needs its next roll", false)
	}
	jpg, why, err := p.Covered(ctx, ref, 0)
	switch {
	case errors.Is(err, browser.ErrRefUnknown):
		return OpNotSent, browserRefusal(browser.CodeRefUnknown, "the page has no field, control or link "+ref+": read it with browse_open first", false)
	case err != nil:
		return OpNotSent, browserRefusal(browser.CodeBrowserDown, "the picture couldn't be taken", false)
	case why != "":
		words, ok := lookWhy[why]
		if !ok {
			why, words = browser.LookUncovered, lookWhy[browser.LookUncovered]
		}
		return OpNotSent, browserRefusal(why, words, false)
	}
	v := map[string]any{"site": site, "url": toldURL(ctx, url), "picture": "image/jpeg", "covered": "password, card and code fields, and other sites' frames"}
	r := browserAnswer(v)
	// The text first, as every answer has it; the picture after it.
	r["content"] = append(r["content"].([]map[string]string), map[string]string{"type": "image", "data": base64.StdEncoding.EncodeToString(jpg), "mimeType": "image/jpeg"})
	return OpDone, r
}
