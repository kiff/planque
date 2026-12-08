package planque

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// browse_product: a product page's own facts, as its structured data
// states them (schema.org Product and Offer), for a taf's picks. tafs cloud
// builds a products item's shop facts (title, price, earlier price, seller,
// delivery, returns) only from a read kept here, never from the taf's text:
// so each read is kept under its own id, with the account, connection, taf,
// run and call it was made in, the page's final address after redirects,
// and when it was read. Nothing is clicked or typed: the page is opened and
// read, as browse_checkout reads a checkout.
//
// The facts are planque's typing of the page's structured data
// (browser.CheckProduct): money as minor units in an ISO 4217 currency,
// never the page's display string; an earlier price only from a structured
// strikethrough, in the price's currency and above it; delivery and returns
// only from their structured fields, never the page's prose, which in a
// signed-in session can carry the person's own name and address. A fact the
// page doesn't state is absent.

// CodeProductOff: a browse_product refused while PLANQUE_PRODUCT is off,
// before any browser opens, on a grant that took the tool while it was on.
const CodeProductOff = "product_off"

// productKept is how long a product read counts for a pick: a run's window.
// After it the read is gone, and a pick that names it names nothing.
const productKept = time.Hour

// skProduct is a kept product read's key, by its id, under the account.
func skProduct(id string) string { return "PRODUCT#" + id }

// productRecord is a product read as browse_product kept it.
type productRecord struct {
	ID string `json:"id"`
	// Tenant, Grant, Agent (the taf), Run and Op are the call's: a pick is
	// held to the same account, taf and run.
	Tenant string `json:"tenant"`
	Grant  string `json:"grant"`
	Agent  string `json:"agent"`
	Run    string `json:"run,omitempty"`
	Op     string `json:"op,omitempty"`
	// Site is the grant's site the page is on; URL the page's final address
	// after redirects, as the browser landed on it (the shop's real page),
	// masked as the taf was given it (answerURL): a token in its query or
	// fragment is never kept.
	Site    string          `json:"site"`
	URL     string          `json:"url"`
	Product browser.Product `json:"product"`
	// Source is where the facts were read: "json-ld" or "microdata".
	Source string    `json:"source"`
	ReadAt time.Time `json:"read_at"`
}

// productReadID is a new read's id.
var productReadID = func() string { return "prd_" + rand.Text() }

// browseProduct answers the product page's facts and keeps them for a
// pick, under a new read_id. A page that states no product, or several,
// answers why, and nothing is kept.
func (s *Server) browseProduct(ctx context.Context, g *Grant, p permit.Permit, site string, page browser.Page) (string, any) {
	pr, why := browser.CheckProduct(page.Product)
	if why != "" {
		return OpDone, browserAnswer(map[string]any{"site": site, "url": answerURL(page.URL), "title": browser.MaskShown(page.Title, ""),
			"product": nil, "code": browser.CodeNoProduct, "why": why})
	}
	rec := productRecord{ID: productReadID(), Tenant: g.Tenant, Grant: g.ID, Agent: g.Request.Agent, Run: p.Run, Op: p.Op,
		Site: site, URL: answerURL(page.URL), Product: pr, Source: page.Product.Source, ReadAt: s.now().UTC()}
	it := store.Item{PK: tenantPK(g.Tenant), SK: skProduct(rec.ID), Ver: 1, TTL: rec.ReadAt.Add(productKept).Unix()}
	if err := putDoc(ctx, s.KV, it, rec, store.Cond{}); err != nil {
		return OpDone, browserRefusal(CodeRecordUnavailable, "the product was read but couldn't be kept for a pick", true)
	}
	return OpDone, browserAnswer(productAnswer(rec))
}

// productAnswer is a kept read as the taf reads it: its id, the page, and
// the facts (their names already masked as page text is, CheckProduct).
// Money is in minor units.
func productAnswer(rec productRecord) map[string]any {
	pr := rec.Product
	return map[string]any{"read_id": rec.ID, "site": rec.Site, "url": answerURL(rec.URL), "read_at": rec.ReadAt.Format(time.RFC3339),
		"kept_until": rec.ReadAt.Add(productKept).Format(time.RFC3339), "product": pr}
}
