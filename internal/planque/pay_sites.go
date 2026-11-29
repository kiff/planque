package planque

import (
	"errors"
	"log/slog"
	"strings"

	"github.com/kiff/planque/internal/browser"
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
		log.Error("the hosted browser pays nowhere: PLANQUE_BROWSER_PAY_SITES was refused", slog.String("err", err.Error()))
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
		// A shop's own name, never a suffix many shops share: the list takes
		// each name's subdomains too.
		if !strings.Contains(site, ".") || isPublicSuffix(site) || sharedShopHost(site) {
			return nil, errors.New("PLANQUE_BROWSER_PAY_SITES: " + site + " is a suffix many sites share, not one shop's name")
		}
		out = append(out, site)
	}
	return out, nil
}

// sharedShopHosts are hosted-shop platforms whose subdomains are many shops:
// listing one would pay at every shop on it.
var sharedShopHosts = []string{"myshopify.com", "shopifypreview.com", "wixsite.com", "square.site", "squarespace.com", "bigcartel.com", "ecwid.com", "company.site", "webflow.io", "storenvy.com", "tictail.com", "lightspeedhq.com"}

// sharedShopHost says site is such a platform, or under one.
func sharedShopHost(site string) bool {
	for _, h := range sharedShopHosts {
		if site == h || strings.HasSuffix(site, "."+h) {
			return true
		}
	}
	return false
}
