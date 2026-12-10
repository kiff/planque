package planque

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/stepkey"
	"github.com/kiff/planque/internal/store"
)

// maxPayDescribes bounds the live describes one read keeps (one per pay op).
const maxPayDescribes = 16

// registrableOf is the registrable domain of u's host (the Public Suffix
// List's), as KIFF checks the url's host against it.
func registrableOf(u string) (string, bool) {
	p, err := url.Parse(u)
	if err != nil || p.Hostname() == "" {
		return "", false
	}
	return browser.RegistrableDomain(p.Hostname())
}

// A purchase case from a browse_pay (Thune v1): before KIFF decides a pay,
// its gateway asks planque to describe it, and builds the case only from
// what planque answers, never from the taf's arguments. The describe is the
// pay itself with the gateway's header KIFF-Checkout-Describe naming the
// pay's operation, under KIFF's permit for "<op>:describe". planque answers
// the checkout it read and kept at browse_checkout (lines, total, currency,
// shipping, tax, merchant, delivery address, and the seller's Stripe profile
// with the host it was read from), signed with its describe key under its own
// label. No browser starts and nothing reaches the site; the taf is told
// nothing. At the pay itself planque still checks the page against the same
// record, so what runs is what was described.

// CheckoutDescribeHeader asks a browse_pay to describe its checkout: the
// pay's operation. A taf can't set it: the gateway sends only its own.
const CheckoutDescribeHeader = "KIFF-Checkout-Describe"

// labelCheckout is what planque signs a checkout's block under: not the
// sealed fill's label, so neither block passes for the other. v2 is v1 with
// the total in minor units at the currency's ISO 4217 exponent, the site's
// registrable domain, the block's own expiry and a single-use nonce: KIFF
// takes a pay's amount from total_minor only, never parsing total.
const labelCheckout = "planque/checkout/v2"

// describedKept is how long a block counts after its read: KIFF refuses one
// past its expires, and a release after it describes the pay again.
const describedKept = 15 * time.Minute

var describeOp = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// describeAgain is a later describe's suffix: KIFF describes a held pay again
// once its block has expired, under "<op>:describe:<n>", n from 2 to 9999 with
// no leading zero, counted on the pay's call (each operation answers once, and
// past 9999 KIFF describes no more).
var describeAgain = regexp.MustCompile(`^:describe(:[2-9]|:[1-9][0-9]{1,3})?$`)

// describePermitFor says permitOp is a describe of the pay op: "<op>:describe",
// or "<op>:describe:<n>" for a later one.
func describePermitFor(permitOp, op string) bool {
	rest, ok := strings.CutPrefix(permitOp, op)
	return ok && describeAgain.MatchString(rest)
}

type checkoutHeaderKey struct{}

// withCheckoutHeader keeps a call's checkout-describe header, or "bad"
// when it doesn't read (the call is then refused).
func withCheckoutHeader(ctx context.Context, h http.Header) context.Context {
	v := strings.TrimSpace(h.Get(CheckoutDescribeHeader))
	if v == "" {
		return ctx
	}
	if !describeOp.MatchString(v) {
		v = "\x00bad"
	}
	return context.WithValue(ctx, checkoutHeaderKey{}, v)
}

func checkoutHeaderFrom(ctx context.Context) string {
	v, _ := ctx.Value(checkoutHeaderKey{}).(string)
	return v
}

// checkoutBlock is what planque signs for a pay's checkout, as KIFF builds
// a purchase case from it (FromCheckout).
type checkoutBlock struct {
	V          string         `json:"v"`
	Tenant     string         `json:"tenant"`
	Op         string         `json:"op"`
	Grant      string         `json:"grant"`
	Site       string         `json:"site"`
	URL        string         `json:"url"`
	Ref        string         `json:"ref"`
	Lines      []browser.Line `json:"lines"`
	Total      string         `json:"total"`
	TotalMinor int64          `json:"total_minor"`
	Scale      int            `json:"scale"`
	Currency   string         `json:"currency"`
	Shipping   string         `json:"shipping,omitempty"`
	Tax        string         `json:"tax,omitempty"`
	// TaxIncluded: the page says the total includes the tax (true) or adds
	// it (false); left out when it doesn't say. KIFF holds it to the figures.
	TaxIncluded       *bool             `json:"tax_included,omitempty"`
	Merchant          *browser.Merchant `json:"merchant,omitempty"`
	Delivery          *browser.Address  `json:"delivery,omitempty"`
	StripeProfile     string            `json:"stripe_profile,omitempty"`
	StripeProfileFrom string            `json:"stripe_profile_from,omitempty"`
	SiteDomain        string            `json:"site_domain"`
	ReadAt            time.Time         `json:"read_at"`
	Expires           time.Time         `json:"expires"`
	Nonce             string            `json:"nonce"`
	// Tokens says planque can pay this checkout by token: the seller names
	// its Stripe profile and planque's token client is set (tokensOn). Left
	// out, KIFF pays by card fill, never asking for a token planque can't
	// issue (kiff/cloud contract CheckoutBlock.Tokens).
	Tokens bool `json:"tokens,omitempty"`
}

// describedPay is what a describe signed for a pay's op, kept on the
// checkout's record: a pay runs only on a read described for its op. A new
// read replaces the record, and with it every describe of the read before.
type describedPay struct {
	TotalMinor int64     `json:"total_minor"`
	Nonce      string    `json:"nonce"`
	Expires    time.Time `json:"expires"`
}

// describeCheckout answers the gateway's describe of the pay a: the kept
// checkout read for a.URL, signed. A pay with no kept read, one past its
// time, or one whose earlier pay ended unknown, gets no block.
func (s *Server) describeCheckout(ctx context.Context, g *Grant, p permit.Permit, a browserArgs, op string) (string, any) {
	switch {
	case op == "\x00bad":
		return OpNotSent, browserRefusal(CodeBadArguments, "the checkout describe header doesn't read", false)
	case a.CheckoutDescribe != op:
		return OpNotSent, browserRefusal(CodeBadArguments, "a pay's describe carries checkout_describe, the pay's op, as its header does", false)
	case !describePermitFor(p.Op, op):
		return OpNotSent, browserRefusal(CodePermitInvalid, "the describe's permit isn't for this pay's describe", false)
	case s.ChromeSigner == nil:
		return OpNotSent, browserRefusal(browser.CodeBrowserDown, "planque can't sign a checkout's description here", false)
	case a.Ref == "" || len(a.Steps) > 0:
		return OpNotSent, browserRefusal(CodeBadArguments, "a pay's describe names its url and the control that pays, and nothing else", false)
	}
	var rec checkoutRecord
	it, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skCheckout(g.ID, a.URL), &rec)
	if errors.Is(err, errNotFound) {
		return OpNotSent, browserRefusal(browser.CodeTotalUnread, "no total was read on this checkout: read it with "+checkoutName(g)+" first", false)
	} else if err != nil {
		return OpNotSent, browserRefusal(CodeRecordUnavailable, "planque could not read the checkout's record", false)
	}
	expires := rec.ReadAt.UTC().Add(describedKept)
	switch {
	case !s.now().Before(rec.ReadAt.Add(checkoutKept)) || !s.now().Before(expires):
		return OpNotSent, browserRefusal(browser.CodeTotalUnread, "the checkout was read too long ago: read it again first", false)
	case !rec.UnknownAt.IsZero():
		return OpNotSent, browserRefusal(browser.CodeOutcomeUnknown, "an earlier pay on this checkout ended without a known outcome, so it isn't described again", false)
	}
	co := rec.Checkout
	// A page holding a delivery address its read doesn't show (a hidden
	// ship_line1, or two address sets) is never described: KIFF would
	// otherwise open a purchase that ships somewhere the owner never saw.
	if co.DeliveryConflict {
		return OpNotSent, browserRefusal(browser.CodeDeliveryConflict, "this checkout holds a delivery address its page doesn't show (a hidden field, or two addresses): nothing was paid", false)
	}
	scale, ok := isoExponent(co.Currency)
	if !ok {
		return OpNotSent, browserRefusal(browser.CodeTotalUnread, "the checkout's currency "+co.Currency+" has no ISO 4217 minor unit", false)
	}
	minor, ok := minorOf(co.Total, scale)
	if !ok {
		return OpNotSent, browserRefusal(browser.CodeTotalUnread, "the checkout's total "+co.Total+" doesn't read as an amount in "+co.Currency+": read it again", false)
	}
	domain, ok := registrableOf(a.URL)
	if !ok {
		return OpNotSent, browserRefusal(CodeBadArguments, "the checkout's address has no registrable domain", false)
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return OpNotSent, browserRefusal(browser.CodeBrowserDown, "planque could not sign the checkout's description", false)
	}
	b := checkoutBlock{V: labelCheckout, Tenant: g.Tenant, Op: op, Grant: g.ID, Site: rec.Site, URL: a.URL, Ref: a.Ref,
		Lines: co.Lines, Total: co.Total, TotalMinor: minor, Scale: scale, Currency: co.Currency, Shipping: co.Shipping, Tax: co.Tax, TaxIncluded: co.TaxIncluded,
		Merchant: co.Merchant, Delivery: co.Delivery, StripeProfile: co.StripeProfile, StripeProfileFrom: co.StripeProfileFrom,
		SiteDomain: domain, ReadAt: rec.ReadAt.UTC(), Expires: expires, Nonce: base64.RawURLEncoding.EncodeToString(nonce),
		Tokens: co.StripeProfile != "" && s.tokensOn()}
	if b.Lines == nil {
		b.Lines = []browser.Line{}
	}
	sig, err := stepkey.SignBody(ctx, s.ChromeSigner, labelCheckout, b)
	if err != nil {
		return OpNotSent, browserRefusal(browser.CodeBrowserDown, "planque could not sign the checkout's description", false)
	}
	// Kept before it's answered, on the read it describes: a pay runs only
	// on a read described for its op, and a read replaced meanwhile fails
	// this write.
	if rec.Described == nil {
		rec.Described = map[string]describedPay{}
	}
	rec.Described[op] = describedPay{TotalMinor: minor, Nonce: b.Nonce, Expires: expires}
	for o, d := range rec.Described {
		if !s.now().Before(d.Expires) && o != op {
			delete(rec.Described, o)
		}
	}
	if len(rec.Described) > maxPayDescribes {
		return OpNotSent, browserRefusal(CodeBadArguments, "this checkout was described for too many pays: read it again", false)
	}
	if err := putDoc(ctx, s.KV, store.Item{PK: it.PK, SK: it.SK, Ver: it.Ver + 1, TTL: it.TTL}, rec, store.Cond{Ver: &it.Ver}); err != nil {
		return OpNotSent, browserRefusal(CodeRecordUnavailable, "the checkout changed while it was described: describe it again", false)
	}
	s.log().InfoContext(ctx, "checkout described", slog.String("grant", g.ID), slog.String("op", op), slog.String("site", rec.Site))
	block, _ := json.Marshal(b)
	res := toolResult("Described for the owner's purchase.", false)
	res["structuredContent"] = map[string]any{"browser_block": map[string]any{"block": json.RawMessage(block), "sig": sig}}
	return OpDone, res
}
