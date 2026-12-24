package browser

import (
	_ "embed"
	"encoding/json"
	"strings"
)

//go:embed any-site.json
var anySiteJSON []byte

var anySite = func() struct{ ours, signIn, personal []string } {
	var v struct {
		Ours     []string `json:"ours"`
		SignIn   []string `json:"sign_in"`
		Personal []string `json:"personal"`
	}
	if err := json.Unmarshal(anySiteJSON, &v); err != nil || len(v.Ours) == 0 || len(v.SignIn) == 0 || len(v.Personal) == 0 {
		panic("browser: any-site.json can't be read")
	}
	return struct{ ours, signIn, personal []string }{v.Ours, v.SignIn, v.Personal}
}()

// AnySiteRefused says why a connection with no site list never opens host,
// or "" when the site check leaves it open. Such a connection was asked
// before a site list was required, and planque already refuses it at every
// call (grantSitesRefusal, sites_unsafe); this is defense in depth, should
// that refusal ever be loosened. It never opens: our own sites and the
// connection service's (any-site.json ours), sign-in, account and console
// pages (sign_in), a person's mail, files, messages and business bank
// (personal), and the sensitive sites the owner's Chrome blocks
// (SensitiveHost). host is read as Allowed reads it: lower case, with no
// trailing dot.
func AnySiteRefused(host string) string {
	switch {
	case under(host, anySite.ours):
		return host + " is one of our own sites, which a connection with no site list never opens"
	case under(host, anySite.signIn):
		return host + " is a sign-in, account or console page, which a connection with no site list never opens"
	case under(host, anySite.personal):
		return host + " is a person's mail, files, messages or bank, which a connection with no site list never opens"
	case SensitiveHost(host):
		return host + " is a sensitive site, which a connection with no site list never opens"
	}
	return ""
}

// HostedClosed says why planque's own browser never opens host, listed or not, or "" where it may: our own sites, and the sites
// the owner's Chrome holds as sensitive (SensitiveHost), a bank's, a payment, investment or crypto account's, an adult or a
// pirated site's and a password manager's. In a paired Chrome one of those opens on a yes of its own, signed on the phone for
// that site; this browser has no such yes, so it's closed here.
func HostedClosed(host string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	switch {
	case under(host, anySite.ours):
		return host + " is one of our own sites, which a taf never opens"
	case SensitiveHost(host):
		return host + " is of a kind that planque's browser never opens: a bank's, a payment, investment or crypto account's, a password manager's, an adult or a pirated site"
	}
	return ""
}

// under says host is one of sites or a subdomain of one.
func under(host string, sites []string) bool {
	for _, s := range sites {
		if host == s || len(host) > len(s) && host[len(host)-len(s)-1:] == "."+s {
			return true
		}
	}
	return false
}
