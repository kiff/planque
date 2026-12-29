package planque

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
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
	Source string `json:"source"`
	// Way is how the page was read: "plain_get" for browse_product_data; empty,
	// the browser (browse_product).
	Way    string    `json:"way,omitempty"`
	ReadAt time.Time `json:"read_at"`
}

// productReadID is a new read's id.
var productReadID = func() string { return "prd_" + rand.Text() }

// browseProduct answers the product page's facts and keeps them for a
// pick, under a new read_id. A page that states no product, or several,
// answers why, and nothing is kept.
func (s *Server) browseProduct(ctx context.Context, g *Grant, p permit.Permit, site string, page browser.Page) (string, any) {
	return s.keepProduct(ctx, g, p, site, page, "")
}

// keepProduct types a page's product read and keeps it for a pick, read the
// way way says ("" the browser, wayPlainGet browse_product_data).
func (s *Server) keepProduct(ctx context.Context, g *Grant, p permit.Permit, site string, page browser.Page, way string) (string, any) {
	pr, why := browser.CheckProduct(page.Product)
	if why != "" && (page.Product == nil || page.Product.Count == 0) {
		// Many shops state no product in data, and their price and form are in the page's own words: the way on is to read
		// those, with the grant's own open, never a dead end. Named only where the taf has that tool.
		if open := s.sharedToolName(ctx, g, browseOpen); open != "" {
			why += ": its price and what it sells may be in its own words, so open it with " + open + " and read them there"
		}
	}
	if why != "" {
		return OpDone, browserAnswer(sayWaiting(map[string]any{"site": site, "url": toldPage(ctx, page), "title": browser.MaskShown(page.Title, ""),
			"product": nil, "code": browser.CodeNoProduct, "why": why}, page))
	}
	rec := productRecord{ID: productReadID(), Tenant: g.Tenant, Grant: g.ID, Agent: g.Request.Agent, Run: p.Run, Op: p.Op,
		Site: site, URL: answerURL(page.URL), Product: pr, Source: productSource(page.Product.Source), Way: way, ReadAt: s.now().UTC()}
	it := store.Item{PK: tenantPK(g.Tenant), SK: skProduct(rec.ID), Ver: 1, TTL: rec.ReadAt.Add(productKept).Unix()}
	if err := putDoc(ctx, s.KV, it, rec, store.Cond{}); err != nil {
		return OpDone, browserRefusal(CodeRecordUnavailable, "the product was read but couldn't be kept for a pick", true)
	}
	if s.PictureHosts {
		s.registerPictureHosts(ctx, g, page, pr.Image)
	}
	return OpDone, browserAnswer(productAnswer(rec))
}

// maxPictureHosts is how many image hosts one registration names, as KIFF
// takes them.
const maxPictureHosts = 10

// pictureHosts is what KIFF is told of a product page: its host and the
// hosts it loaded an image from (the worker's own record, never the page's
// markup), the product image's host first when it loaded, at most
// maxPictureHosts. ok is false when there is nothing to tell: the page's
// host isn't a name or is a blocked site (browser.AnySiteRefused), or no
// image loaded from a host that isn't one.
func pictureHosts(pageURL string, loaded []string, image string) (kiff.PictureHosts, bool) {
	u, err := url.Parse(pageURL)
	if err != nil || u.Scheme != "https" {
		return kiff.PictureHosts{}, false
	}
	page := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if page == "" || net.ParseIP(page) != nil || browser.AnySiteRefused(page) != "" {
		return kiff.PictureHosts{}, false
	}
	// A blocked site's host (any-site.json and the sensitive sites, as the
	// browser and the owner's Chrome refuse them) is never one KIFF fetches
	// from, even as another page's image host.
	shown := slices.DeleteFunc(slices.Clone(loaded), func(h string) bool { return browser.AnySiteRefused(h) != "" })
	hosts := make([]string, 0, maxPictureHosts)
	if iu, err := url.Parse(image); err == nil {
		if h := strings.TrimSuffix(strings.ToLower(iu.Hostname()), "."); slices.Contains(shown, h) {
			hosts = append(hosts, h)
		}
	}
	for _, h := range shown {
		if len(hosts) == maxPictureHosts {
			break
		}
		if !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		return kiff.PictureHosts{}, false
	}
	return kiff.PictureHosts{PageHost: page, ImageHosts: hosts}, true
}

// registerPictureHosts tells KIFF the product page's image hosts under the
// account's connector key, before the answer goes back, so the taf's
// picture can be fetched. Best effort: a failure is logged with KIFF's
// code, never an address, and the read answers all the same (KIFF then
// shows no picture).
func (s *Server) registerPictureHosts(ctx context.Context, g *Grant, page browser.Page, image string) {
	h, ok := pictureHosts(page.URL, page.ImageHosts, image)
	if !ok || s.KIFF == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tellWait)
	defer cancel()
	key, err := s.connectorKey(ctx, g.Tenant)
	if err == nil {
		err = s.KIFF.RegisterPictureHosts(ctx, key, h)
	}
	if err != nil {
		s.log().WarnContext(ctx, "picture hosts not told to KIFF", slog.String("grant", g.ID), slog.Int("hosts", len(h.ImageHosts)), logerr.Err(err))
	}
}

// productSource is where a read says its facts came from, kept only as one
// of the two the worker reads: "json-ld" or "microdata"; anything else, "".
func productSource(s string) string {
	if s == "json-ld" || s == "microdata" {
		return s
	}
	return ""
}

// productAnswer is a kept read as the taf reads it: its id, the page, and
// the facts (their names already masked as page text is, CheckProduct).
// Money is in minor units.
func productAnswer(rec productRecord) map[string]any {
	pr := rec.Product
	out := map[string]any{"read_id": rec.ID, "site": rec.Site, "url": answerURL(rec.URL), "read_at": rec.ReadAt.Format(time.RFC3339),
		"kept_until": rec.ReadAt.Add(productKept).Format(time.RFC3339), "product": pr}
	if rec.Way != "" {
		out["way"] = rec.Way
	}
	return out
}
