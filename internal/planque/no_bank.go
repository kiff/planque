package planque

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Qonto, a bank, isn't connected through planque, by any way in and on any account: not by its own server, a key, a sign-in
// whose resource is the bank's, a catalog entry, or the managed connector. A grant from before is approved for nothing and
// has no call sent; it can only be disconnected. And whatever server a tool is on, one that gives a bank's own approval is
// never served: that's the account holder's own act.

// onQonto: raw is a URL on qonto.com or one of its subdomains.
func onQonto(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return h == "qonto.com" || strings.HasSuffix(h, ".qonto.com")
}

// isQontoGrant: a grant whose server, sign-in, API base or managed app is the bank's.
func isQontoGrant(g *Grant) bool {
	if c := g.Request.Connector; c != nil && provedKey(c.Toolkit) == QontoEntry {
		return true
	}
	return onQonto(g.Request.Server) || onQonto(g.Vendor.Resource) || g.Request.API != nil && onQonto(g.Request.API.Base)
}

// entryIsQonto: a catalog entry on the bank's domain: its server, its API base or any of its bases, or its registered
// application's server.
func (s *Server) entryIsQonto(e CatalogEntry) bool {
	if onQonto(e.Server) || onQonto(s.Applications[e.Application].Server) {
		return true
	}
	return e.API != nil && (onQonto(e.API.Base) || onQonto(e.API.URL) || slices.ContainsFunc(e.API.Bases, onQonto))
}

// QontoEntry was planque's own entry for the bank, and its name at the managed connector: asked for, it's refused.
const QontoEntry = "qonto"

// notManaged says an app isn't offered through the managed connector: Stripe, which planque's own entry connects with test
// mode, and the bank.
func notManaged(toolkit string) bool {
	app := provedKey(toolkit)
	return app == stripeToolkit || app == QontoEntry
}

func writeQontoUnavailable(w http.ResponseWriter) {
	writeJSON(w, http.StatusForbidden, map[string]string{"code": CodeQontoUnavailable, "error": "Qonto can't be connected through tafs"})
}

// bankApprovals are the tools that approve or decline a request at a bank (a transfer, a card).
var bankApprovals = []string{"approve_request", "decline_request"}

func bankApproval(tool string) bool { return slices.Contains(bankApprovals, tool) }
