package browser

import (
	_ "embed"
	"strings"
)

// The Public Suffix List (public_suffix_list.dat, MPL 2.0, refreshed with
// tools/publicsuffix.sh): the names under which anyone may register their
// own. That's ICANN's ("com", "co.uk") and its private section's shared
// hosts ("github.io", "vercel.app", "myshopify.com", "blogspot.com"). A
// browser grant's site covers its subdomains, so a site that is itself a
// public suffix would reach every other owner's site under it.
//
//go:embed public_suffix_list.dat
var publicSuffixRaw string

// publicSuffixes are the list's rules: "x" a suffix, "*.x" every name one
// label under x, "!x" an exception to a wildcard. privateSuffixes are the
// plain rules of its private section (after "===BEGIN PRIVATE DOMAINS==="):
// a company's shared host ("github.io", "httpbin.org"), never a registry's.
var publicSuffixes, privateSuffixes = func() (map[string]bool, map[string]bool) {
	m, private := map[string]bool{}, map[string]bool{}
	inPrivate := false
	for _, line := range strings.Split(publicSuffixRaw, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "===BEGIN PRIVATE DOMAINS===") {
			inPrivate = true
		}
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		m[strings.ToLower(line)] = true
		if inPrivate {
			private[strings.ToLower(line)] = true
		}
	}
	return m, private
}()

// PrivateSuffix says name is itself a rule of the list's private section and
// of no ICANN rule: a shared host a company runs, which can also serve its own
// site at that very name (httpbin.org answers its own pages, while each
// x.httpbin.org is someone else's). A wildcard's or an ICANN suffix never is.
func PrivateSuffix(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	return privateSuffixes[name] && !icannSuffix(name)
}

// icannSuffix says the list's ICANN section names name, or a wildcard there
// covers it.
func icannSuffix(name string) bool {
	if publicSuffixes[name] && !privateSuffixes[name] {
		return true
	}
	if _, parent, ok := strings.Cut(name, "."); ok && publicSuffixes["*."+parent] && !privateSuffixes["*."+parent] {
		return true
	}
	return false
}

// PublicSuffix reports that name (a host name, lower case) is itself a
// public suffix: a rule of the list, or one label under a wildcard rule that
// no exception names. A name under a suffix ("shop.github.io") isn't one.
func PublicSuffix(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	if name == "" {
		return false
	}
	if publicSuffixes[name] {
		return true
	}
	if publicSuffixes["!"+name] {
		return false
	}
	if _, parent, ok := strings.Cut(name, "."); ok && publicSuffixes["*."+parent] {
		return true
	}
	return false
}

// RegistrableDomain is the name its owner registered for host (lower case,
// ASCII): the public suffix it sits under and one label more, as
// "shop.example.co.uk" → "example.co.uk" and "a.b.github.io" → "b.github.io".
// A host that is itself a public suffix, an IP address or empty has none.
func RegistrableDomain(host string) (string, bool) {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" || strings.Trim(host, "0123456789.:[]") == "" || PublicSuffix(host) {
		return "", false
	}
	labels := strings.Split(host, ".")
	// The longest suffix of host that is a public suffix: the registrable
	// domain is the name one label longer. A host under no listed suffix
	// counts its last label as one (the list's default rule "*").
	for i := 1; i < len(labels); i++ {
		if PublicSuffix(strings.Join(labels[i:], ".")) {
			return strings.Join(labels[i-1:], "."), true
		}
	}
	if len(labels) < 2 {
		return "", false
	}
	return strings.Join(labels[len(labels)-2:], "."), true
}
