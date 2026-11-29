package planque

import (
	"errors"
	"strings"

	"github.com/kiff/planque/internal/browser"
)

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

// BrowserPaySitesFrom reads PLANQUE_BROWSER_PAY_SITES: the test shops the
// hosted browser pays at, as host names separated by commas
// ("shop.example,fake-shop.example"). Unset or empty, none. A name that isn't
// a host stops planque starting.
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
		if !strings.Contains(site, ".") || isPublicSuffix(site) {
			return nil, errors.New("PLANQUE_BROWSER_PAY_SITES: " + site + " is a suffix many sites share, not one shop's name")
		}
		out = append(out, site)
	}
	return out, nil
}
