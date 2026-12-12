package browser

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
)

// CodeSiteNotNamed: on a paired Chrome with the owner's full scope, a host
// the Card doesn't name, for what only a named site gets: a mail, files,
// messages, health, government or sensitive site's page, or a write-class
// act (planque's chromeFullAct). A sign-in or console page never opens.
const CodeSiteNotNamed = "site_not_named"

//go:embed named-only.json
var namedOnlyJSON []byte

var namedOnly = func() struct {
	health, government []string
	labels             *regexp.Regexp
} {
	var v struct {
		Health     []string `json:"health"`
		Government []string `json:"government"`
		Labels     string   `json:"labels"`
	}
	if err := json.Unmarshal(namedOnlyJSON, &v); err != nil || len(v.Health) == 0 || len(v.Government) == 0 || v.Labels == "" {
		panic("browser: named-only.json can't be read")
	}
	return struct {
		health, government []string
		labels             *regexp.Regexp
	}{v.Health, v.Government, regexp.MustCompile(`(?i)` + v.Labels)}
}()

// Ours says host is one of our own sites or the connection service's
// (any-site.json ours): a taf never opens one, named or not, so it never
// approves, signs or changes a Card.
func Ours(host string) bool {
	return under(host, anySite.ours)
}

// SignIn says host is a page where a person signs in to an account or runs a
// cloud's console (any-site.json sign_in): a taf never opens one, named or
// not, since it never signs in for the person.
func SignIn(host string) bool {
	return under(host, anySite.signIn)
}

// NamedOnly says why host opens only where the Card names it, or "": a
// person's mail, files or messages (any-site.json personal), a health or
// government site (named-only.json), or a sensitive one (SensitiveHost),
// whose naming the owner's phone signs one by one. host is read as Allowed
// reads it.
func NamedOnly(host string) string {
	switch {
	case under(host, anySite.personal):
		return host + " is a person's mail, files or messages"
	case under(host, namedOnly.health) || under(host, namedOnly.government) || namedOnly.labels.MatchString(host):
		return host + " is a health or government site"
	case SensitiveHost(host):
		return host + " is a sensitive site"
	}
	return ""
}

// Named says host is one of named or a subdomain of one.
func Named(host string, named []string) bool {
	return under(host, named)
}

// AllowedFull says why raw isn't a URL a paired Chrome with the owner's full
// scope may open: its code and words, or "" when it is. Ours and sign-in pages
// answer CodeSiteBlocked, the code the extension answers for the sites it
// never opens, so both sides say the same: a scope that lists no sites has
// nothing for a site to be "not listed" on. It opens any public
// site, read as Allowed reads it (https, a name in ASCII, never an address
// or a local name), but our own (Ours) and sign-in pages (SignIn), never,
// and those NamedOnly names,
// which open only where named, the Card's named sites, lists them.
func AllowedFull(raw string, named []string) (code, why string) {
	host, code, why := hostAllowed(raw)
	if code != "" {
		return code, why
	}
	if Ours(host) {
		return CodeSiteBlocked, host + " is one of our own sites, which a taf never opens"
	}
	if SignIn(host) {
		return CodeSiteBlocked, host + " is a sign-in, account or console page, which a taf never opens, named or not"
	}
	if why := NamedOnly(host); why != "" && !Named(host, named) {
		return CodeSiteNotNamed, why + ", which opens only where the Card names it (" + namedList(named) + ")"
	}
	return "", ""
}

func namedList(named []string) string {
	if len(named) == 0 {
		return "it names none"
	}
	return "it names " + strings.Join(named, ", ")
}
