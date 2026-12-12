package browser

import "strings"

// ExactMark starts a grant's site that reaches one host only, never a host
// under it: "=httpbin.org". Only a private-section suffix is named so
// (CheckSite): the company's own site at the shared host's name, with every
// other owner's site under it left out. A reader that doesn't know the mark
// matches no host with it (no host is "=httpbin.org" or ends in
// ".=httpbin.org"), so it refuses rather than widens.
const ExactMark = "="

// ExactSite is the host an exact site names, and true; else site, false.
func ExactSite(site string) (string, bool) {
	if h, ok := strings.CutPrefix(site, ExactMark); ok {
		return h, true
	}
	return site, false
}

// SiteHost is the host a grant's site names, without its exact mark: what
// words show the owner, and what a lease or a page is keyed by.
func SiteHost(site string) string {
	h, _ := ExactSite(site)
	return h
}

// SiteCovers says a grant's site reaches host: the site itself or a host
// under it, or, for an exact site, that one host only. Case and a trailing
// dot don't count, on either side.
func SiteCovers(site, host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	s, exact := ExactSite(strings.ToLower(strings.TrimSpace(site)))
	s = strings.TrimSuffix(s, ".")
	if s == "" || host == "" {
		return false
	}
	if exact {
		return host == s
	}
	return host == s || strings.HasSuffix(host, "."+s)
}

// SitesCover says one of a grant's sites reaches host (SiteCovers).
func SitesCover(sites []string, host string) bool {
	for _, s := range sites {
		if SiteCovers(s, host) {
			return true
		}
	}
	return false
}
