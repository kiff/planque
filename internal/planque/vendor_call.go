package planque

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/kiff"
)

// filledPart stands in a call's address for a whole part of its path that each call fills in.
const filledPart = "{}"

// aFilledPart is a part of an operation's path that is one parameter and nothing beside it; aPlainPart one that's sent as it's
// written, whoever reads it: no escape, no parameter in it, nothing that ends a path.
var (
	aFilledPart = regexp.MustCompile(`^\{[^{}]+\}$`)
	aPlainPart  = regexp.MustCompile(`^[A-Za-z0-9._~!$&'()*+,;=:@-]+$`)
)

// vendorCallOf is where t's calls go, for KIFF: on a person's own key a tool is an operation of the vendor's description, and its
// name says nothing that holds. It's the method and path that the description had when the grant was approved, at the grant's own
// address, as openapi's Request sends them: the host in lower case, the path in the vendor's own letters. nil wherever that isn't
// one address: a managed app, a vendor's own server, a browser, a query in the path, a parameter that's a piece of a part, a
// path that somebody could tidy into another.
func vendorCallOf(g *Grant, t GrantedTool) *kiff.VendorCall {
	if !pinnedAPI(g) || isTelegram(g) || t.Method == "" {
		return nil
	}
	u, err := url.Parse(strings.TrimRight(g.Request.API.Base, "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil
	}
	parts := strings.Split(u.EscapedPath()+t.Path, "/")
	if parts[0] != "" || len(parts) < 2 {
		return nil
	}
	for i, p := range parts[1:] {
		switch {
		case aFilledPart.MatchString(p):
			parts[i+1] = filledPart
		case !aPlainPart.MatchString(p) || p == "." || p == "..":
			return nil
		}
	}
	return &kiff.VendorCall{Method: t.Method, Address: hostAsSent(u) + strings.Join(parts, "/")}
}

// goesTo says that a request of method to target is the call c says, part for part, with something in each part that's filled in.
func goesTo(c *kiff.VendorCall, method, target string) bool {
	u, err := url.Parse(target)
	if err != nil || method != c.Method {
		return false
	}
	return slices.EqualFunc(strings.Split(c.Address, "/"), strings.Split(hostAsSent(u)+u.EscapedPath(), "/"), func(said, sent string) bool {
		return said == sent || said == filledPart && sent != "" && sent != "." && sent != ".."
	})
}

// hostAsSent is u's host in lower case, with its port where that isn't https's own.
func hostAsSent(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && p != "443" {
		host += ":" + p
	}
	return host
}
