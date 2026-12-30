package planque

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/permit"
)

// browse_product_data: a product page's structured data read without a browser
// (the worker's plain session, browserworker/plain.go). It's browse_product's
// read by another way: the same grant, sites, Card class (it opens pages),
// pace, page budget and PLANQUE_PRODUCT switch, and the same typed facts kept
// under a prd_ read for an hour (keepProduct), marked way "plain_get". It
// sends no sign-in and keeps none: the session is started with no state and
// none is kept after it. A site that refused the hosted browser isn't read
// this way either: a plain GET never goes round a site's bot check.

// wayPlainGet marks a product read kept by browse_product_data; wayCatalog
// one it read from the shop's own public catalog (catalog: true, the
// worker's catalog.go).
const (
	wayPlainGet = "plain_get"
	wayCatalog  = "catalog"
)

// productData reads raw's product by the worker's plain session and keeps
// it, or answers why not, naming the shop's host.
func (s *Server) productData(ctx context.Context, g *Grant, p permit.Permit, raw string, sites []string, catalog bool) (string, any) {
	host := shopHost(raw)
	if s.Browser == nil {
		return OpNotSent, browserRefusal(browser.CodeBrowserDown, "no browser worker is configured", false)
	}
	// Only a worker that takes a plain session: an older one would refuse
	// the start, or worse, start a browser.
	worker, state, n := s.plainWorker(ctx)
	if state != workerCurrent || n < browser.ProductDataContract {
		s.log().InfoContext(ctx, "browse_product_data refused: the worker doesn't take a plain read", slog.String("grant", g.ID), slog.String("worker", state), slog.Int("worker_contract", n))
		return OpNotSent, browserRefusal(browser.CodeBrowserDown, "planque's worker can't read a page without a browser yet: read "+host+" with browse_product", false)
	}
	// A catalog read only of a worker that takes one: an older one would
	// read the page's structured data and answer it as the catalog's.
	if catalog && n < browser.ProductCatalogContract {
		s.log().InfoContext(ctx, "browse_product_data refused: the worker doesn't read a catalog", slog.String("grant", g.ID), slog.Int("worker_contract", n))
		return OpNotSent, browserRefusal(browser.CodeBrowserDown, "planque's worker can't read a shop's catalog yet: read "+host+" with browse_product_data without catalog", false)
	}
	if code, why := s.pageBudgetRefusal(ctx, g, p.Run, raw); code != "" {
		return OpNotSent, browserRefusal(code, why, false)
	}
	s.endRunWithSites(ctx, g)
	ctx = withCallBegan(ctx, time.Now())
	// A taf's call keeps its place in the line by its grant (browser_line.go).
	ctx = withLineGrant(ctx, g.ID)
	lctx := withPlainRead(ctx)
	if s.PlainBrowser != nil {
		lctx = withOwnWorker(lctx)
	}
	lease, left, err := s.leaseForCall(lctx, g.Tenant, sites, p)
	if err != nil {
		return OpNotSent, leaseRefusal(ctx, err, left)
	}
	defer s.dropBrowserLease(context.WithoutCancel(ctx), lease)
	sess, err := s.startHosted(ctx, worker, lease, browser.Start{Grant: g.ID, Sites: sites, Plain: true, Catalog: catalog})
	if err != nil {
		return OpNotSent, s.startRefused(ctx, g, productData, err)
	}
	// Its pace goes back to planque for the next session, browser or not; a
	// plain session has no state, and none is kept.
	defer func() {
		if _, err := s.closeHosted(context.WithoutCancel(ctx), sess, lease, nil); err != nil {
			s.log().WarnContext(ctx, "plain read not closed", slog.String("grant", g.ID), logerr.Err(err))
		}
	}()
	if !p.Live(s.now()) {
		return OpNotSent, refusal(CodePermitExpired, "Not sent: the permit expired before the call could be sent.")
	}
	page, err := sess.Open(ctx, raw)
	if pe := (*browser.PlainReadError)(nil); errors.As(err, &pe) {
		// With the page's own status: "page_status" alone hides whether the
		// shop turned the agent away or had no such page.
		s.log().InfoContext(ctx, "browse_product_data refused", slog.String("grant", g.ID), slog.String("code", pe.Code), slog.Int("status", pe.Status))
		return OpNotSent, plainRefusal(host, pe)
	}
	if err != nil {
		return OpNotSent, s.browserDown(ctx, g, productData, "the page couldn't be read", err)
	}
	// The page it reached, not the URL asked for: off the sites, it isn't
	// read (the worker refuses such a redirect too).
	if code, why := grantAllowed(g, page.URL); code != "" {
		return OpNotSent, browserRefusal(code, "the page redirected: "+why, false)
	}
	way := wayPlainGet
	if catalog {
		way = wayCatalog
	}
	return s.keepProduct(ctx, g, p, browser.Site(page.URL), page, way)
}

// plainRefusal is a plain read's refusal as answered: its code, the shop's
// host, and what the agent can do. Nothing of the page's body is in it.
func plainRefusal(host string, e *browser.PlainReadError) map[string]any {
	why := host + " couldn't be read without a browser"
	switch e.Code {
	case browser.CodePlainRobots:
		why = host + "'s robots.txt doesn't let the agent read that page"
	case browser.CodePlainPacedClosed:
		why = host + "'s robots.txt asks for a longer pause between pages than the agent keeps"
	case browser.CodePlainStatus:
		why = host + " answered HTTP " + strconv.Itoa(e.Status) + " to a plain request: read it with " + browseProduct
	case browser.CodePlainTooBig:
		why = host + "'s page is larger than a plain read takes: read it with " + browseProduct
	case browser.CodePlainNotHTML:
		why = host + "'s page isn't a web page"
	case browser.CodePlainRedirects:
		why = host + "'s page redirected too many times"
	case browser.CodeSiteNotListed:
		why = host + "'s page redirected off the connection's sites"
	case browser.CodeBadURL:
		why = "the page, or a redirect from " + host + ", isn't an https page"
	case browser.CodeAddressPrivate:
		why = host + " isn't a public address"
	case browser.CodePlainUnreachable:
		why = host + " couldn't be reached in time"
	case browser.CodeCatalogNone:
		why = host + "'s page names no public catalog planque reads: read the page with browse_product_data without catalog, or with " + browseProduct
	case browser.CodeCatalogStatus:
		why = host + "'s catalog answered HTTP " + strconv.Itoa(e.Status) + ": read the page with browse_product_data without catalog"
	case browser.CodeCatalogTooBig:
		why = host + "'s catalog answer is larger than planque takes: read the page with browse_product_data without catalog"
	case browser.CodeCatalogNotJSON:
		why = host + "'s catalog didn't answer a product: read the page with browse_product_data without catalog"
	}
	r := browserRefusal(e.Code, why, false)
	sc := r["structuredContent"].(map[string]any)
	sc["site"] = host
	if e.Code == browser.CodePlainStatus || e.Code == browser.CodeCatalogStatus {
		sc["status"] = e.Status
	}
	return r
}

// shopHost is a URL's host as an answer names it, "" when it has none.
func shopHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}
