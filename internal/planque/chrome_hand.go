package planque

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/stepkey"
	"github.com/kiff/planque/internal/store"
)

// A hand-over (tafs docs/chrome-panel.md, "A step handed to the person"): a
// taf hands the person one thing to do in the page (a card number, a check,
// a click), the extension shows it, and the step is answered at once as
// handed. The person's Done or Not now comes back later as its own signed
// message, kept here until the taf reads it.

// noteHandOutcome writes what became of a hand-over onto its call's record
// (OP#<grant>#<op>, the browse_hand call's own operation). Best effort: the record is evidence beside the
// taf's own read, and a write that fails is logged, never retried into the
// person's answer.
func (s *Server) noteHandOutcome(ctx context.Context, h chromeHand) {
	if h.Tenant == "" || h.Grant == "" || h.Op == "" || h.Why == sendNotKnown {
		// A send that may have gone has no end to write: its call's record keeps it let go, and it reads unknown.
		return
	}
	// Only what reads as it should is recorded: the two page_says values, a decimal total and a three-letter currency,
	// each total with its own currency. Anything else the extension sent is left out.
	line := &handOutcome{Outcome: h.Outcome, Site: h.Site, Why: h.Why, At: s.now().UTC()}
	if recordedAmount(h.Total, h.Currency) {
		line.TotalAtHand, line.CurrencyAtHand = h.Total, h.Currency
	}
	if h.Page != nil {
		if h.Page.PageSays == "order_confirmed" || h.Page.PageSays == "not_seen" {
			line.PageSays = h.Page.PageSays
		}
		if c := h.Page.Checkout; c != nil && recordedAmount(c.Total, c.Currency) {
			line.TotalAtDone, line.CurrencyAtDone = c.Total, c.Currency
		}
	}
	var op operation
	it, err := getDoc(ctx, s.KV, tenantPK(h.Tenant), skOp(h.Grant, h.Op), &op)
	if err != nil {
		s.log().WarnContext(ctx, "chrome hand: outcome not recorded", slog.String("grant", h.Grant), logerr.Err(err))
		return
	}
	// Written once, whoever reads the end first, the taf or KIFF (hands.go); only an end that was judged to have lapsed gives
	// way to the person's own answer, if it comes after all.
	if op.Hand != nil && !(op.Hand.Outcome == handExpired && answered(h.Outcome)) {
		return
	}
	// Beside a send its person let go, only "sent" can still be true: any other end, a lapse judged by whoever reads first
	// among them, stays unwritten, and every reader says unknown from the record.
	if op.SendLetGo && h.Outcome != handSent {
		return
	}
	op.Hand = line
	if err := putDoc(ctx, s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: it.TTL, Lease: it.Lease}, op, store.Cond{Ver: &it.Ver}); err != nil {
		s.log().WarnContext(ctx, "chrome hand: outcome not recorded", slog.String("grant", h.Grant), logerr.Err(err))
		return
	}
	s.log().InfoContext(ctx, "chrome hand: outcome recorded", slog.String("grant", h.Grant), slog.String("outcome", h.Outcome), slog.String("page_says", line.PageSays))
}

var (
	recordedTotal    = regexp.MustCompile(`^\d{1,12}(\.\d{1,3})?$`)
	recordedCurrency = regexp.MustCompile(`^[A-Z]{3}$`)
)

// recordedAmount is whether a total and its currency read as a decimal amount and an ISO 4217 code.
func recordedAmount(total, currency string) bool {
	return recordedTotal.MatchString(total) && recordedCurrency.MatchString(currency)
}

// handOpenFor is how long a hand-over waits for the person; handKeptFor is
// how long its item lives at all, so a taf that never asks leaves nothing.
const (
	handOpenFor  = 30 * time.Minute
	handKeptFor  = time.Hour
	maxHandWords = 280
)

// Outcomes of a hand-over, as the taf reads them.
const (
	handWaiting  = "waiting"
	handDone     = "done"
	handDeclined = "declined"
	handExpired  = "expired"
	// handSent: a held send's hand-over, sent by the person (send_hand.go).
	handSent = "sent"
)

func pkChromeHand(chrome, hand string) string { return "CHROMEHAND#" + chrome + "#" + hand }

// pkChromeHandOpen is the grant's latest hand-over in the owner's Chrome: the
// key of its kept item, so a call can tell whether it's still open
// (handOpenOn) without listing the Chrome's hand-overs.
func pkChromeHandOpen(grant string) string { return "CHROMEHANDOPEN#" + grant }

type handOpenNote struct {
	Hand string `json:"hand"`
}

// noteHandOpen marks pk as the grant's open hand-over until its half hour ends.
func (s *Server) noteHandOpen(ctx context.Context, grant, pk string, opened time.Time) error {
	it := store.Item{PK: pkChromeHandOpen(grant), SK: "-", TTL: opened.Add(handOpenFor).Unix()}
	return putDoc(ctx, s.KV, it, handOpenNote{Hand: pk}, store.Cond{})
}

// handOpenOn is whether the grant's latest hand-over is still waiting for the
// person: kept, this grant's, unanswered and inside its half hour. Only a
// note or a hand-over that isn't there means none; any other store error is
// returned, and the call is refused for it (fail closed), so a Chrome before
// 0.2.31 is never read mid-hand-over while the store can't say.
func (s *Server) handOpenOn(ctx context.Context, grant string) (bool, error) {
	var n handOpenNote
	if _, err := getDoc(ctx, s.KV, pkChromeHandOpen(grant), "-", &n); errors.Is(err, errNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if n.Hand == "" {
		return false, nil
	}
	var h chromeHand
	if _, err := getDoc(ctx, s.KV, n.Hand, "-", &h); errors.Is(err, errNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return h.Grant == grant && h.Outcome == "" && s.now().Sub(h.Opened) < handOpenFor, nil
}

// checkoutFacts is a paying page's facts only, as the owner's Chrome sends
// them from 0.2.31: its address, title, checkout and payment frame, with no
// text, fields, controls or links.
func checkoutFacts(p browser.Page) browser.Page {
	return browser.Page{URL: p.URL, Title: p.Title, Checkout: p.Checkout, PaymentFrame: p.PaymentFrame, CheckoutOnly: true, PageSays: p.PageSays}
}

// handPaymentVersion is the first extension version that keeps a paying
// page's Done and the reads after it to the checkout's facts (tafs#2668): an
// older Chrome is never handed a step at all.
const handPaymentVersion = "0.2.31"

// codeExtensionUpdate refuses a hand-over to a Chrome before
// handPaymentVersion, and a step that says it submits nothing to one before
// fenceActsVersion.
const codeExtensionUpdate = "extension_update"

// fenceActsVersion is the first extension version that runs every act that
// doesn't submit under its send fence: a select, a check or back that says
// submits: false goes to no older Chrome.
const fenceActsVersion = "0.2.38"

// fenceActsWhy is the refusal of such a step to an older Chrome.
const fenceActsWhy = "update the tafs extension for a select, a check or back that says submits: false: the owner's Chrome runs a version before 0.2.38, which doesn't hold what those steps send. Nothing was run. Leave submits out on those steps, and the call is asked of the owner first"

// chromeHand is one hand-over: whose it is, what the taf asked, and once the
// person answered, how, and the page after (values blanked).
type chromeHand struct {
	Tenant  string        `json:"tenant"`
	Grant   string        `json:"grant"`
	Run     string        `json:"run"`
	Words   string        `json:"words"`
	Ref     string        `json:"ref,omitempty"`
	Opened  time.Time     `json:"opened"`
	Outcome string        `json:"outcome,omitempty"`
	Page    *browser.Page `json:"page,omitempty"`
	// Op is the browse_hand call's own operation (its permit's op), whose
	// record gets the hand-over's line (noteHandOutcome); Run is the Chrome
	// session's, which may be an earlier call's.
	Op string `json:"op,omitempty"`
	// Site and the checkout's total and currency when the hand-over was
	// made, for its line in the call's record (noteHandOutcome).
	Site     string `json:"site,omitempty"`
	Total    string `json:"total,omitempty"`
	Currency string `json:"currency,omitempty"`
	// Send is a held send's hand-over (send_hand.go): where the held request
	// goes, and Why, how it ended when nothing was sent (sendGaveUp,
	// sendMoved, sendLapsed). No body or field value is ever kept here.
	Send *handSend `json:"send,omitempty"`
	Why  string    `json:"why,omitempty"`
	// Hand is the hand-over's own id, as the taf reads it, and AgentRun the
	// kiff/agents run KIFF signed into the call's permit (permit.Run): the
	// run a note of its answer is for (hand_note.go).
	Hand     string `json:"hand,omitempty"`
	AgentRun string `json:"agent_run,omitempty"`
}

var (
	errHandUnknown  = errors.New("unknown_hand")
	errHandExpired  = errors.New("expired")
	errHandAnswered = errors.New("already answered")
)

// handWordsRefusal is why a taf's words can't be shown as a hand-over, or "":
// plain text, 1 to 280 characters, with no control or direction characters,
// refused rather than stripped (the extension checks the same).
func handWordsRefusal(words string) string {
	if !utf8.ValidString(words) {
		return "the words aren't text"
	}
	n := utf8.RuneCountInString(words)
	if n < 1 || n > maxHandWords {
		return "the words are 1 to 280 characters"
	}
	for _, r := range words {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == ' ' || r == ' ' {
			return "the words hold a control or direction character"
		}
	}
	return ""
}

// blankFields is the page with nothing a person typed or chose in it: every
// field's value goes, and with it a checkbox's state and a select's choice
// (both read into Value). The page's own text stays, masked as any read: a page
// that echoes what was typed shows it there, as in any read.
func blankFields(p browser.Page) browser.Page {
	if len(p.Fields) == 0 {
		return p
	}
	fields := make([]browser.Field, len(p.Fields))
	for i, f := range p.Fields {
		f.Value = ""
		fields[i] = f
	}
	p.Fields = fields
	return p
}

// keepHand keeps a hand-over just handed to chrome as step hand.
func (s *Server) keepHand(ctx context.Context, chrome, hand string, h chromeHand) error {
	return s.keepHandAt(ctx, pkChromeHand(chrome, hand), h)
}

// keepHandAt keeps a hand-over under pk: the owner's Chrome's, or the
// hosted browser's (pkHostedHand).
func (s *Server) keepHandAt(ctx context.Context, pk string, h chromeHand) error {
	it := store.Item{PK: pk, SK: "-", TTL: h.Opened.Add(handKeptFor).Unix()}
	if err := putDoc(ctx, s.KV, it, h, store.Cond{NotExists: true}); err != nil {
		return err
	}
	endingOf(ctx).handed = true
	return nil
}

// answerHand keeps the person's answer to hand, sent by chrome: the first one
// only (a resend is errHandAnswered, which the extension takes as kept), and
// only within the half hour. The page is kept with its values blanked,
// whatever the extension sent.
func (s *Server) answerHand(ctx context.Context, chrome, hand, outcome string, page *browser.Page) error {
	return s.answerHandAt(ctx, pkChromeHand(chrome, hand), outcome, page)
}

// answerHandAt is answerHand for the hand-over kept under pk.
func (s *Server) answerHandAt(ctx context.Context, pk, outcome string, page *browser.Page) error {
	if outcome != handDone && outcome != handDeclined {
		return errHandUnknown
	}
	return s.settleHandAt(ctx, pk, outcome, "", page)
}

// settleHandAt keeps outcome as the hand-over's answer, with why it ended
// when nothing was done: planque's own, for a held send's hand-over, whose
// outcome no extension message names.
func (s *Server) settleHandAt(ctx context.Context, pk, outcome, why string, page *browser.Page) error {
	var h chromeHand
	it, err := getDoc(ctx, s.KV, pk, "-", &h)
	if errors.Is(err, errNotFound) {
		return errHandUnknown
	} else if err != nil {
		return err
	}
	if h.Outcome != "" {
		return errHandAnswered
	}
	if s.now().Sub(h.Opened) >= handOpenFor {
		return errHandExpired
	}
	h.Outcome, h.Why = outcome, why
	if page != nil && (outcome == handDone || outcome == handSent) {
		blank := blankFields(*page)
		// A page that takes a payment, sent with its text (a Chrome before 0.2.31, or a hand-over begun on the cart that
		// ended on the payment page): planque keeps its facts only, never what a card preview mirrored of what was typed.
		if !blank.CheckoutOnly && (browser.CanPay(blank) || blank.Checkout != nil) {
			blank = checkoutFacts(blank)
		}
		h.Page = &blank
	}
	if err := putDoc(ctx, s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: it.TTL}, h, store.Cond{Ver: &it.Ver}); err != nil {
		return err
	}
	// Kept: its line goes onto the call's record too, once, and the run that waits for it is told, from what's kept. A send
	// whose release can't say whether it went tells the run nothing: no answer it takes is true of it, and the run's own wait
	// ends, where its read of the hand-over says that nobody knows (browseHandResult).
	s.noteHandOutcome(ctx, h)
	if h.Why != sendNotKnown {
		s.tellHand(ctx, h)
	}
	return nil
}

// readHand is what the taf reads of hand, for its grant only: waiting,
// expired, or the answer, which is then gone (read once).
func (s *Server) readHand(ctx context.Context, chrome, hand, grant string) (chromeHand, error) {
	return s.readHandAt(ctx, pkChromeHand(chrome, hand), grant, handOpenFor)
}

// readHandAt is readHand for the hand-over kept under pk, which waits for
// the person for openFor.
func (s *Server) readHandAt(ctx context.Context, pk, grant string, openFor time.Duration) (chromeHand, error) {
	var h chromeHand
	it, err := getDoc(ctx, s.KV, pk, "-", &h)
	if errors.Is(err, errNotFound) || err == nil && h.Grant != grant {
		return chromeHand{}, errHandUnknown
	} else if err != nil {
		return chromeHand{}, err
	}
	switch {
	case h.Outcome != "":
		_, _, _ = s.KV.Delete(ctx, it.PK, it.SK)
		return h, nil
	case s.now().Sub(h.Opened) >= openFor:
		_, _, _ = s.KV.Delete(ctx, it.PK, it.SK)
		h.Outcome = handExpired
		s.noteHandOutcome(ctx, h)
		return h, nil
	default:
		h.Outcome = handWaiting
		return h, nil
	}
}

// browseHand hands the person one thing to do in the page the call opened:
// the words checked, the ref (if any) one of that read's fields or controls,
// then a signed "hand" step. The extension answers it at once as handed; the
// run stays open for the person, and the taf gets the hand-over's id. prev is
// the grant's latest read before this call opened the page again.
func (s *Server) browseHand(ctx context.Context, g *Grant, sess *chromeSession, a browserArgs, page browser.Page, prev *chromeRead, op string) (string, any) {
	if why := handWordsRefusal(a.Words); why != "" {
		return OpNotSent, browserRefusal(CodeBadArguments, why, false)
	}
	if now := browser.Read(page); a.Read == "" || now != a.Read && !sameHandTarget(prev, a, page) {
		s.noteChromeRefusal(ctx, g, browseHand, browser.CodePageChanged, page.URL)
		// The page as it is now is this connection's latest read (callChrome
		// kept it): named next time, it's the read the hand-over checks, so
		// the taf needs no other call to get it.
		return OpNotSent, s.withPage(ctx, g, sess, browserRefusal(browser.CodePageChanged, "the page isn't the read named ("+a.Read+"); it reads as "+now+
			" now. Hand it over again naming read "+now+" exactly, or open the page again with "+s.openToolName(ctx, g)+" and name the read its answer gives", false), page)
	}
	if a.Ref != "" && !pageHasRef(page, a.Ref) {
		return OpNotSent, s.withPage(ctx, g, sess, browserRefusal(CodeBadArguments, "ref "+a.Ref+" isn't a field or control of that read", false), page)
	}
	// A Chrome before 0.2.31 would send a paying page's whole text back on Done, and on every read after it (a hand-over can
	// begin on the cart and end on the payment page): nothing is handed to it, on any page, until the extension is updated.
	if !versionAtLeast(sess.version, handPaymentVersion) {
		return OpNotSent, notRouted(browserRefusal(codeExtensionUpdate, chromeWhy[codeExtensionUpdate], false))
	}
	st := chromeStep{Op: "hand", ReadID: sess.readID, Hand: &chromeHandStep{Words: a.Words, Ref: a.Ref}}
	// The id the step goes out with is the hand-over's: kept before it is sent,
	// so an answer can never come for a hand-over planque doesn't know.
	id := chromeStepID(sess.run, sess.n+1)
	opened := s.now()
	kept := chromeHand{Tenant: g.Tenant, Grant: g.ID, Run: sess.run, Op: op, Words: a.Words, Ref: a.Ref, Opened: opened, Site: browser.Site(page.URL),
		Hand: id, AgentRun: sess.agentRun}
	if page.Checkout != nil {
		kept.Total, kept.Currency = page.Checkout.Total, page.Checkout.Currency
	}
	if err := s.keepHand(ctx, sess.chrome, id, kept); err != nil {
		return OpNotSent, browserRefusal(CodeRecordUnavailable, "planque could not keep the hand-over", false)
	}
	// Until the person answers, the grant's other calls are refused (hand_open): a hand-over whose note can't be kept isn't
	// sent, so no Chrome is ever handed a step planque can't hold the grant for.
	if err := s.noteHandOpen(ctx, g.ID, pkChromeHand(sess.chrome, id), opened); err != nil {
		_, _, _ = s.KV.Delete(ctx, pkChromeHand(sess.chrome, id), "-")
		return OpNotSent, browserRefusal(CodeRecordUnavailable, "planque could not keep the hand-over", false)
	}
	if _, err := sess.stepPage(ctx, st); err != nil {
		_, _, _ = s.KV.Delete(ctx, pkChromeHand(sess.chrome, id), "-")
		return OpNotSent, chromeFailed(err, 0)
	}
	sess.kept = true
	return OpDone, browserAnswer(map[string]any{"state": "handed", "hand": id, "next": s.handNext(g, sess.agentRun)})
}

// handNext is what the taf does once a step is handed over. When its run
// will be told the person's answer (HandNotes, and a run KIFF named that a
// note can carry), it reads the answer now: its run waits on "waiting" and
// goes on by itself once the person answers. Otherwise it ends its turn and
// reads the answer once the person writes that they're done, as before.
func (s *Server) handNext(g *Grant, agentRun string) string {
	read := grantToolName(g, browseHandResult)
	if s.HandNotes.on() && noteID(agentRun) {
		return "The person does it in their Chrome, in their own time. Tell them in a line what to do there, then read their answer now with " + read +
			" and this hand: while they haven't answered, your run waits, and it goes on by itself once they do."
	}
	return "The person does it in their Chrome, in their own time. End your turn now and tell them you're waiting for them; once they write that they're done, read their answer with " + read + " and this hand."
}

// sameHandTarget is whether a hand-over still lands where the taf read it on
// a page whose read changed between loads (a news item, a rotating link): the
// read named is the grant's latest, the page is at the same address, and the
// element handed, if any, has the same ref, kind and label as in that read.
// The person does the step themselves, so only where it's shown has to
// hold; an act still runs only on the exact read it was built from.
func sameHandTarget(prev *chromeRead, a browserArgs, page browser.Page) bool {
	if prev == nil || prev.Read != a.Read || strings.SplitN(prev.URL, "#", 2)[0] != strings.SplitN(page.URL, "#", 2)[0] {
		return false
	}
	if a.Ref == "" {
		return true
	}
	for _, was := range prev.Parts {
		if was.Ref != a.Ref {
			continue
		}
		if was.Kind == "link" {
			// A hand-over is a field or a control; a link is kept for an
			// approved step's re-bind only.
			return false
		}
		for _, now := range readParts(page) {
			if now.Ref == a.Ref {
				return now == was
			}
		}
		return false
	}
	return false
}

// browseHandResult is the person's answer to one of this grant's hand-overs.
func (s *Server) browseHandResult(ctx context.Context, g *Grant, a browserArgs) (string, any) {
	if a.Hand == "" || a.URL != "" || a.Read != "" || a.Words != "" || len(a.Steps) > 0 || a.Ref != "" || a.Offset != 0 {
		return OpNotSent, browserRefusal(CodeBadArguments, browseHandResult+" takes hand, the id browse_hand answered, and nothing else", false)
	}
	var h chromeHand
	var err error
	if chromeGrant(g) {
		h, err = s.readHand(ctx, g.Request.Browser.Chrome, a.Hand, g.ID)
	} else {
		h, err = s.readHostedHand(ctx, g, a.Hand)
	}
	if errors.Is(err, errHandUnknown) {
		return OpNotSent, browserRefusal(CodeBadArguments, "no hand-over "+a.Hand+" of this connection (or its answer was read already)", false)
	} else if err != nil {
		return OpNotSent, browserRefusal(CodeRecordUnavailable, "planque could not read the hand-over", false)
	}
	if !answered(h.Outcome) && h.Outcome != handWaiting && s.sendMayHaveGone(ctx, g, h) {
		// Never "expired" for a send its person let go: it may have reached the site, and doing the step again could do it
		// twice. KIFF's own question says the same (hands.go).
		return OpDone, browserAnswer(map[string]any{"hand": a.Hand, "state": handUnknown,
			"next": "The person let this send go, and whether it reached the site can't be told. Don't do the step again: look at the site first (its order list, or the mail it sends), and tell the person it may have gone."})
	}
	out := map[string]any{"hand": a.Hand, "state": h.Outcome}
	// A held send that ended with nothing sent says why: it lapsed, its page
	// stopped waiting, or its page moved to a payment or off the sites.
	if h.Why != "" {
		out["why"] = h.Why
	}
	if h.Outcome == handWaiting {
		// Asked again at once, the answer is the same: a taf that polls keeps the
		// owner's Chrome busy and the person waiting on it.
		out["next"] = "The person hasn't answered yet. End your turn now and tell them you're waiting; don't ask again until they write that they're done."
	}
	if h.Page != nil {
		tag := fenceTag()
		out["site"], out["read"], out["page"] = browser.Site(h.Page.URL), s.keepShown(ctx, g, *h.Page), browser.Mask(*h.Page, maxPageText)
		// What the page said of the order after Done: the page's claim, which a page can fake, never a purchase.
		switch h.Page.PageSays {
		case "order_confirmed":
			out["page_says"] = "order_confirmed"
			out["page_says_why"] = "The shop's page says the order is placed. That's the page's own claim, which a page can fake: say it as the page's words, never as bought, and never count it as a spend."
		case "not_seen":
			out["page_says"] = "not_seen"
			out["page_says_why"] = "No order confirmation was seen on the page after the person's Done. That says nothing either way: don't say it's bought, and don't say it failed. Say the shop's order email or its site will confirm it."
		}
		if h.Page.CheckoutOnly {
			out["checkout_only"] = true
			out["checkout_only_why"] = "The person's step was on a page that takes a payment, so only its checkout's facts came back (the address, lines, total and currency), never its text. Its reads stay that way until the page moves on, such as to the shop's confirmation."
		}
		return OpDone, fencedAnswer(out, tag)
	}
	return OpDone, browserAnswer(out)
}

// grantToolName is the name g gives tool, as the taf calls it; the tool's own
// name when g has none by it.
func grantToolName(g *Grant, tool string) string {
	for _, t := range g.Tools {
		if t.Tool == tool && t.Name != "" {
			return t.Name
		}
	}
	return tool
}

// pageHasRef says ref is one of the page's fields or controls.
func pageHasRef(p browser.Page, ref string) bool {
	for _, f := range p.Fields {
		if f.Ref == ref {
			return true
		}
	}
	for _, c := range p.Controls {
		if c.Ref == ref {
			return true
		}
	}
	return false
}

// labelHand is what the extension signs a hand-over's answer under (kiff/tafs
// chrome/src/crypto.js LABEL.hand): never a step's result.
const labelHand = "tafs-chrome/hand/v1"

// maxHandResult bounds a hand_result message, page and all: the relay's own cap.
const maxHandResult = 120 << 10

// handSignedBody is what the Chrome signs in a hand_result: the hand-over's
// id, the person's outcome, and the page when one came back.
type handSignedBody struct {
	Hand    string          `json:"hand"`
	Outcome string          `json:"outcome"`
	Page    json.RawMessage `json:"page,omitempty"`
}

// handSigned reads a hand_result message m: what its Chrome signed, and the
// signature. False when it names no hand-over or carries no signature.
func handSigned(m map[string]json.RawMessage) (handSignedBody, string, bool) {
	var signed handSignedBody
	var sig string
	_ = json.Unmarshal(m["hand"], &signed.Hand)
	_ = json.Unmarshal(m["outcome"], &signed.Outcome)
	signed.Page = m["page"]
	if json.Unmarshal(m["sig"], &sig) != nil || signed.Hand == "" {
		return signed, "", false
	}
	return signed, sig, true
}

// relayHandResult keeps the person's answer to a hand-over, from the Chrome it
// was handed to, signed by that Chrome's key; any ready connection of it, after
// any reconnect. The first answer is kept; a resend is answered as kept.
func (s *Server) relayHandResult(ctx context.Context, connID string, conn chromeConn, body []byte, m map[string]json.RawMessage) {
	var hand string
	_ = json.Unmarshal(m["hand"], &hand)
	refuse := func(code string) {
		s.relayPost(ctx, connID, map[string]any{"type": "hand_refused", "hand": hand, "code": code})
	}
	if len(body) > maxHandResult {
		refuse("too_large")
		return
	}
	signed, sig, ok := handSigned(m)
	if !ok {
		refuse("unsigned")
		return
	}
	var c Chrome
	if _, err := getDoc(ctx, s.KV, tenantPK(conn.Tenant), skChrome(conn.Chrome), &c); err != nil {
		s.relayClose(ctx, connID, closeUnpaired, "this Chrome was unpaired")
		return
	}
	if !stepkey.Verify(c.Key, labelHand, signed, sig) {
		refuse("unsigned")
		return
	}
	var page *browser.Page
	if len(signed.Page) > 0 && string(signed.Page) != "null" {
		var p browser.Page
		if json.Unmarshal(signed.Page, &p) != nil {
			refuse("unsigned")
			return
		}
		page = &p
	}
	switch err := s.answerHand(ctx, conn.Chrome, hand, signed.Outcome, page); {
	case err == nil, errors.Is(err, errHandAnswered):
		s.relayPost(ctx, connID, map[string]any{"type": "hand_kept", "hand": hand})
	case errors.Is(err, errHandExpired):
		refuse("expired")
	case errors.Is(err, errHandUnknown):
		refuse("unknown_hand")
	default:
		s.log().WarnContext(ctx, "chrome hand: not kept", logerr.Err(err))
		refuse("not_kept")
	}
}
