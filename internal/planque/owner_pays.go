package planque

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// The owner pays in their own live view. The owner's own sign-in view is
// opened by the phone's signed ask, never by a taf, and it may reach a page
// that takes a payment: the owner taps through the shop's checkout with what
// the shop already holds (a saved card, its own wallet). Two things hold
// there, whatever the owner does:
//
//   - A card is never typed through planque (the PCI line, 19 and 20 Nov:
//     a live view that typed a card would put planque in scope). Typed text
//     is refused on a page that takes a payment, and on any page when it
//     holds a card number; taps, Enter, Backspace and scroll still go.
//   - The shop's session never outlives the order. The first page that
//     takes a payment deletes the grant's sealed sign-ins, and Done seals
//     nothing from that view, so a saved card at the shop is never a buying
//     power a later run of the grant starts with. A view that lapses or is
//     replaced keeps nothing either.
//
// A taf's hand-over (hosted_hand.go) is unchanged: it ends on such a page.

// The words for the view (why typed text isn't sent, what Done kept, why
// the view ended) are in internal/words, in the person's language.

// livePage is the page a live view's session shows now, read without acting;
// ok is false when the session can't say.
func livePage(ctx context.Context, sess browser.Session) (browser.Page, bool) {
	l, ok := sess.(browser.Looker)
	if !ok {
		return browser.Page{}, false
	}
	p, err := l.Look(ctx)
	if err != nil {
		return browser.Page{}, false
	}
	return p, true
}

// cardInURL says a URL holds a card number, as written or as a site would
// decode it: "+" is a space, each valid %XX its byte, and anything else
// (a stray "%") left as written, so one bad escape never skips the check.
func cardInURL(raw string) bool {
	if browser.MaskText(raw) != raw {
		return true
	}
	// Decoded again as long as it changes (three times at most), so a URL
	// encoded twice ("%2520") is read as the site would end up reading it.
	d := raw
	for i := 0; i < 3; i++ {
		next := lenientUnescape(d)
		if next == d {
			break
		}
		d = next
		if browser.MaskText(d) != d {
			return true
		}
	}
	return false
}

// lenientUnescape decodes a URL as a query would be read, never failing:
// "+" becomes a space, a valid %XX its byte, anything invalid stays as it is.
func lenientUnescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '+':
			b.WriteByte(' ')
		case c == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]):
			b.WriteByte(unhex(s[i+1])<<4 | unhex(s[i+2]))
			i += 2
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func unhex(c byte) byte {
	switch {
	case '0' <= c && c <= '9':
		return c - '0'
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10
	}
	return c - 'A' + 10
}

// typedRefusal is why text the person typed in a live view isn't sent, or
// "": a card number never, and nothing on a page that takes a payment or
// that couldn't be read.
func typedRefusal(l words.Lines, page browser.Page, read bool, text string) string {
	if browser.MaskText(text) != text {
		return l.WhyCardTyped
	}
	if !read {
		return l.WhyPageUnread
	}
	if cardWithFields(page, text) {
		return l.WhyCardTyped
	}
	// By structure, as the view's own paying mark is (browser.CanPay): a
	// page with no payment word that shows a saved card, or takes a payment,
	// still has its security code or expiry typed into it, which no Luhn
	// check catches.
	if browser.CanPay(page) {
		return l.WhyPaymentTyped
	}
	return ""
}

// boxesBack is how many filled fields before the one typed into a card
// typed box by box can span: four boxes of four, or 4-6-5, with room.
const boxesBack = 6

// cardWithFields says text, typed in a live view, would complete a card
// number with what the page's fields already hold, so it isn't sent. The
// view doesn't know which field has the focus, so every one is asked: the
// text after a field's own value, and the values of the fields just
// before it in one form, one group each, then the text, in the next box or
// at the end of that one. A card typed four digits at a time, into one
// field or box by box, is the same card. Digits, their groups and Luhn
// decide (browser.MaskText), never a word on the page: a page Payment()
// misses is asked the same. A secret field shows no value and is skipped
// (a card field is a payment page, which takes nothing typed anyway).
func cardWithFields(page browser.Page, text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	cardIn := func(s string) bool { return browser.MaskText(s) != s }
	fs := page.Fields
	for i := range fs {
		if browser.Secret(fs[i]) || strings.TrimSpace(fs[i].Value) == "" {
			continue
		}
		if before := fs[i].Value; cardIn(before+text) && !cardIn(before) {
			return true
		}
		// The boxes ending at this one: filled, digits only, in one form.
		groups := []string{}
		for j := i; j >= 0 && j > i-boxesBack; j-- {
			v := strings.TrimSpace(fs[j].Value)
			if browser.Secret(fs[j]) || v == "" || !digitsOnly(v) || !sameForm(fs[j].Form, fs[i].Form) {
				break
			}
			groups = append([]string{v}, groups...)
			before := strings.Join(groups, " ")
			if cardIn(before) {
				break
			}
			if cardIn(before+" "+text) || cardIn(before+text) {
				return true
			}
		}
	}
	return false
}

// digitsOnly: s is digits, with spaces or dashes between them.
func digitsOnly(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) && r != ' ' && r != '-' {
			return false
		}
	}
	return true
}

// sameForm: two fields' marks name one form, or neither is in a form.
func sameForm(a, b *browser.FormMark) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Same(*b)
}

// ownerViewPays marks the owner's own view as having reached a page that
// takes a payment, the first time it does: the record says so (Done then
// seals nothing), and the grant's sealed sign-ins are deleted now, so
// nothing of the shop's session survives the view however it ends. A mark
// that can't be written ends the view at once with nothing kept, rather
// than leave a Done that would seal the shop's session; ended says so.
func (s *Server) ownerViewPays(ctx context.Context, g *Grant, rec *signInRecord, site string) (ended bool) {
	if rec.Hand != "" || rec.Paid {
		return false
	}
	if forgot, _ := s.forgetSignIns(ctx, g, site); !forgot {
		s.dropSignIn(ctx, g)
		g.event(s.now(), "the owner's view at "+site+" ended at a page that takes a payment: the connection's saved sign-in couldn't be deleted, and nothing from the view was kept")
		_ = s.saveGrant(ctx, g)
		return true
	}
	marked, first, gone := false, false, false
	for attempt := 0; attempt < 3 && !marked; attempt++ {
		var cur signInRecord
		it, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skBrowserSignIn(g.ID), &cur)
		if errors.Is(err, errNotFound) || (err == nil && cur.Session != rec.Session) {
			// This view is gone or another replaced it: nothing of this one
			// is sealed, and the other is left as it is.
			gone = true
			break
		}
		if err != nil {
			continue
		}
		if cur.Paid {
			marked = true
			break
		}
		cur.Paid = true
		if putDoc(ctx, s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: it.TTL}, cur, store.Cond{Ver: &it.Ver}) == nil {
			marked, first = true, true
		}
	}
	rec.Paid = true
	if gone {
		return true
	}
	if !marked {
		s.dropSignIn(ctx, g)
		s.log().WarnContext(ctx, "the owner's view ended: a payment page couldn't be marked", slog.String("grant", g.ID), slog.String("site", site))
		g.event(s.now(), "the owner's view at "+site+" ended at a page that takes a payment, since planque couldn't record it; nothing from it was kept")
		_ = s.saveGrant(ctx, g)
		return true
	}
	if first {
		g.event(s.now(), "the owner's view reached a page that takes a payment at "+site+": the connection's saved sign-ins were deleted, and nothing from this view will be kept")
		_ = s.saveGrant(ctx, g)
	}
	return false
}

// whyViewEnded answers a view ended by ownerViewPays: the words say what
// was and wasn't done.
func (s *Server) whyViewEnded(ctx context.Context, l words.Lines, g *Grant) string {
	if held, err := s.holdsBrowserState(ctx, g); err != nil || held {
		// Still there: "won't start with it" only when the mark holds the next session.
		if _, marked, err := s.KV.Get(ctx, tenantPK(g.Tenant), skBrowserForget(g.ID)); err == nil && marked {
			return l.WhyNotForgotEnded
		}
		return l.WhyStillThereEnded
	}
	return l.WhyNotKeptSafe
}

// forgetSignIns deletes the grant's sealed sign-ins after a page that takes
// a payment, tried three times, and says so in the log: the read-back that
// the shop's session is gone. False when it couldn't, which callers say.
// Then the grant is marked so its next session deletes them first, or
// doesn't start (openBrowserState); held says the mark was written, and only
// then may the words promise that.
func (s *Server) forgetSignIns(ctx context.Context, g *Grant, site string) (forgot, held bool) {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = s.wipeBrowserState(ctx, g); err == nil {
			s.log().InfoContext(ctx, "browser sign-ins forgotten after a payment page", slog.String("grant", g.ID), slog.String("site", site))
			return true, false
		}
	}
	s.log().WarnContext(ctx, "browser sign-ins not forgotten after a payment page", slog.String("grant", g.ID), slog.String("site", site), logerr.Err(err))
	for attempt := 0; attempt < 3; attempt++ {
		if err = putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skBrowserForget(g.ID), Ver: 1}, map[string]string{"site": site}, store.Cond{}); err == nil {
			return false, true
		}
	}
	s.log().WarnContext(ctx, "browser sign-ins to forget not recorded", slog.String("grant", g.ID), logerr.Err(err))
	return false, false
}

// skBrowserForget marks a grant whose sealed sign-ins a payment page should
// have deleted and couldn't: its next session deletes them first.
func skBrowserForget(id string) string { return "BROWSER_FORGET#" + id }

// errSignInsNotForgotten: the grant's sign-ins were to be forgotten after a
// payment page and still can't be, so no session starts with them.
var errSignInsNotForgotten = errors.New("the saved sign-in a payment page should have removed couldn't be deleted yet")

// forgetPending deletes the grant's sealed sign-ins left after a payment page
// whose delete failed, before any session opens them: nil when there were
// none or they're gone now, errSignInsNotForgotten when they're still there.
func (s *Server) forgetPending(ctx context.Context, g *Grant) error {
	_, ok, err := s.KV.Get(ctx, tenantPK(g.Tenant), skBrowserForget(g.ID))
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if err := s.wipeBrowserState(ctx, g); err != nil {
		s.log().WarnContext(ctx, "browser sign-ins still not forgotten: no session starts", slog.String("grant", g.ID), logerr.Err(err))
		return errSignInsNotForgotten
	}
	_, _, _ = s.KV.Delete(ctx, tenantPK(g.Tenant), skBrowserForget(g.ID))
	s.log().InfoContext(ctx, "browser sign-ins forgotten after a payment page", slog.String("grant", g.ID), slog.String("at", "next session"))
	return nil
}
