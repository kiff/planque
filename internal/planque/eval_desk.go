package planque

import (
	"net/url"
	"path"
	"strings"

	"github.com/kiff/planque/internal/connector/evalconnect"
)

// EvalDeskApp is the app KIFF's reviewed class table names the Eval's fake
// help desk by (kiff/cloud's gateway classes): its reply and label are
// irreversible on review there, so a Card that opens them and counts answers
// them. Only evalDesk gives it, and appSlug never takes it from anything else.
const EvalDeskApp = "kiff-eval-desk"

// evalDesk says g is a key grant to the Eval's fake desk: its API and its
// description both at /desk/ on the Eval connector's own origin
// (PLANQUE_EVAL_CONNECTOR_URL, an https origin as the setting names it),
// for one of that connector's tenants (PLANQUE_EVAL_CONNECTOR_TENANTS).
// Both are planque's settings, never a request's: with either unset, no
// grant is the desk. A grant through a provider, a catalog entry or an MCP
// server never is.
func (s *Server) evalDesk(g *Grant) bool {
	c, _ := s.Connectors[evalconnect.ProviderID].(*evalconnect.Client)
	if c == nil || c.Base == "" || g == nil || g.Tenant == "" || !s.GatedConnectors[evalconnect.ProviderID][g.Tenant] {
		return false
	}
	api := g.Request.API
	if api == nil || g.Request.Connector != nil || g.Request.CatalogEntry != "" || g.Request.Server != "" {
		return false
	}
	origin, err := url.Parse(c.Base)
	if err != nil {
		return false
	}
	return onEvalDesk(origin.Host, api.Base) && onEvalDesk(origin.Host, api.URL)
}

// onEvalDesk says raw is an https address on host exactly, under /desk/,
// written plainly: no user, port other than host's, query, fragment, encoded
// character, dot segment or doubled slash.
func onEvalDesk(host, raw string) bool {
	if strings.Contains(raw, "%") || strings.Contains(raw, "\\") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.RawPath != "" {
		return false
	}
	if !strings.EqualFold(u.Host, host) {
		return false
	}
	p := strings.TrimSuffix(u.Path, "/")
	return path.Clean(p) == p && strings.HasPrefix(p+"/", "/desk/")
}
