package planque

import (
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
)

// browserPays says the hosted browser pays anywhere at all: paying is on and
// a test shop is listed. Off, browse_pay isn't offered, an ask for it is
// refused, and the connections say it doesn't pay, so no Card is drafted
// with money rules every pay would refuse.
func (s *Server) browserPays() bool {
	return s.BrowserPay && len(s.BrowserPaySites) > 0
}

// paysAt says the hosted browser may pay at raw's shop: its host is one of
// BrowserPaySites or under one. None listed, it pays nowhere.
func (s *Server) paysAt(raw string) bool {
	host := browser.Site(raw)
	if host == "" {
		return false
	}
	for _, site := range s.BrowserPaySites {
		if host == site || strings.HasSuffix(host, "."+site) {
			return true
		}
	}
	return false
}

// PaySitesOrNone is PLANQUE_BROWSER_PAY_SITES as planque runs with it: the
// list, or, when any entry is refused, none at all, said once in the log
// naming the entry. A typo in a payment setting fails closed on paying alone:
// the hosted browser pays nowhere, and every other browsing goes on.
func PaySitesOrNone(v string, log *slog.Logger) []string {
	sites, err := BrowserPaySitesFrom(v)
	if err != nil {
		if log == nil {
			log = slog.Default()
		}
		log.Error("the hosted browser pays nowhere: PLANQUE_BROWSER_PAY_SITES was refused", logerr.Err(err))
		return nil
	}
	return sites
}

// BrowserPaySitesFrom reads PLANQUE_BROWSER_PAY_SITES: the test shops the
// hosted browser pays at, as host names separated by commas
// ("shop.example,fake-shop.example"). Unset or empty, none. A name that isn't
// one shop's host is an error, naming it (PaySitesOrNone).
func BrowserPaySitesFrom(v string) ([]string, error) {
	var out []string
	for _, part := range strings.Split(v, ",") {
		site := strings.ToLower(strings.TrimSpace(part))
		if site == "" {
			continue
		}
		if err := browser.CheckSite(site); err != nil {
			return nil, errors.New("PLANQUE_BROWSER_PAY_SITES: " + err.Error())
		}
		// A host shared by path: anyone's content under one host name. The list
		// catches the common ones, not every such host: whoever sets the list
		// still checks that each entry is a shop's own host.
		if pathShared(site) {
			return nil, errors.New("PLANQUE_BROWSER_PAY_SITES: " + site + " serves anyone's content under its paths (a bucket, a repository, a document, a provider's checkout), and a pay site is matched by host alone: list a shop's own host (planque refuses the common shared hosts, not all of them)")
		}
		// A shop's own name, never a suffix many shops share: the list takes
		// each name's subdomains too.
		if !strings.Contains(site, ".") || isPublicSuffix(site) || sharedShopHost(site) || slices.Contains(sharedCloudHosts, site) {
			return nil, errors.New("PLANQUE_BROWSER_PAY_SITES: " + site + " is a suffix many sites share, not one shop's name")
		}
		// Under a cloud root whose tenants sit deeper, only a tenant's own
		// full host, by its shape: a list of regions misses the next one.
		if why := deepTenantRefusal(site); why != "" {
			return nil, errors.New("PLANQUE_BROWSER_PAY_SITES: " + site + " " + why)
		}
		// Nor a parent of one: the list takes each name's subdomains, so
		// on.aws would take every function URL anyone deploys under it.
		if shared := sharedUnder(site); shared != "" {
			return nil, errors.New("PLANQUE_BROWSER_PAY_SITES: " + site + " holds " + shared + ", where anyone has a host: list the shop's own full host")
		}
		out = append(out, site)
	}
	return out, nil
}

// sharedShopHosts are hosted-shop platforms whose subdomains are many shops:
// listing one would pay at every shop on it.
var sharedShopHosts = []string{"myshopify.com", "shopifypreview.com", "wixsite.com", "square.site", "squarespace.com", "bigcartel.com", "ecwid.com", "company.site", "webflow.io", "storenvy.com", "tictail.com", "lightspeedhq.com"}

// sharedCloudHosts are cloud names under which anyone deploys, a test shop's
// own function included: one function's full host under them is listed (its
// own name), never one of these nor a parent of one.
var sharedCloudHosts = []string{"on.aws", "googleusercontent.com", "cloudfunctions.net", "run.app", "azurecontainerapps.io", "azurestaticapps.net", "deno.dev", "supabase.co"}

// pathSharedHosts are hosts many owners share by path, not by name: every
// bucket, repository, document or payment provider's checkout is
// <host>/<owner>/…, and a pay site is matched by its host alone, so listing
// one would pay on a checkout anyone puts there. Neither they nor their
// subdomains are one shop's name. It holds the common ones, not every such
// host: a deny-list can't, so the list's operator still checks each entry.
var pathSharedHosts = []string{"storage.googleapis.com", "storage.cloud.google.com", "raw.githubusercontent.com", "gist.githubusercontent.com",
	"objects.githubusercontent.com", "media.githubusercontent.com", "github.com", "gitlab.com", "bitbucket.org", "codeberg.org",
	"docs.google.com", "drive.google.com", "sites.google.com", "dropbox.com", "dl.dropboxusercontent.com", "s3.amazonaws.com",
	"firebasestorage.googleapis.com", "googleusercontent.com", "blob.core.windows.net",
	// Payment providers' own hosted checkouts and payment links: every merchant's checkout on the provider is
	// <host>/<merchant's session>, so listing one would pay on any merchant's. A shop is never a provider's own
	// domain, so the provider's domain goes whole, its checkout hosts with it (checkout.stripe.com, buy.stripe.com).
	"stripe.com", "paypal.com", "paypal.me", "shopify.com", "square.link", "sumup.com", "pay.google.com",
	"klarna.com", "mollie.com", "adyen.com",
	// Anyone's page, script, file or package under one host: web apps, archives, content by hash, package CDNs,
	// published notes and shared drives.
	"script.google.com", "drive.usercontent.google.com", "web.archive.org", "ipfs.io", "dweb.link", "arweave.net",
	"unpkg.com", "cdn.jsdelivr.net", "notion.so", "onedrive.live.com", "app.box.com", "sourceforge.net", "codepen.io"}

// pathShared says site is a path-shared host or under one.
func pathShared(site string) bool {
	for _, h := range pathSharedHosts {
		if site == h || strings.HasSuffix(site, "."+h) {
			return true
		}
	}
	return false
}

// deepTenantRefusal says why site, under a cloud root whose tenants sit
// more than one label deep, isn't one tenant's own host, or "". A list of
// such names (a region's function URLs) always misses the next region, so
// these go by shape:
//   - on.aws: only a Lambda function's full URL host,
//     <id>.lambda-url.<region>.on.aws; anything shorter (a region, a
//     region's function URLs) holds everyone's functions;
//   - amazonaws.com: nothing. Its names are AWS services' (s3,
//     execute-api.<region>, compute), each holding everyone's hosts, and a
//     test shop is listed by its own function URL host.
func deepTenantRefusal(site string) string {
	switch {
	case site == "on.aws" || strings.HasSuffix(site, ".on.aws"):
		labels := strings.Split(site, ".")
		if len(labels) == 5 && labels[1] == "lambda-url" && labels[0] != "" && labels[2] != "" {
			return ""
		}
		return "is under on.aws, where anyone has a host: list a function's own full URL host (<id>.lambda-url.<region>.on.aws)"
	case site == "amazonaws.com" || strings.HasSuffix(site, ".amazonaws.com"):
		return "is an AWS service's name, where anyone has a host: a test shop is listed by its own function URL host"
	}
	return ""
}

// sharedShopHost says site is such a platform, or under one.
func sharedShopHost(site string) bool {
	for _, h := range sharedShopHosts {
		if site == h || strings.HasSuffix(site, "."+h) {
			return true
		}
	}
	return false
}

// sharedUnder is a shared suffix under site (site is its parent), or "": a
// registry or hosting suffix, or a shared shop or cloud host.
func sharedUnder(site string) string {
	under := func(h string) bool { return strings.HasSuffix(h, "."+site) }
	for h := range publicSuffixes.registry {
		if under(h) {
			return h
		}
	}
	for h := range publicSuffixes.hosting {
		if under(h) {
			return h
		}
	}
	for _, h := range append(append(append([]string{}, sharedShopHosts...), sharedCloudHosts...), pathSharedHosts...) {
		if under(h) {
			return h
		}
	}
	return ""
}
