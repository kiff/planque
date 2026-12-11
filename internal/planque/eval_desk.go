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

// EvalConnectDeskApp is the app KIFF's reviewed class table names the Eval's fake managed connector's desk by
// (kiff/cloud's gateway classes): its slow reply is irreversible on review there, so a Card that opens it and counts
// answers it, as for the REST desk's. Only evalConnectDesk gives it, and appSlug never takes it from anything else:
// a toolkit called evaldesk through any other provider is that toolkit's name, never this app.
const EvalConnectDeskApp = "kiff-eval-connect-desk"

// evalConnectDesk says g is the grant planque's own route builds for the Eval's fake managed connector's desk
// (requestConnectorGrant, from POST …/catalog/connector:evalconnect:evaldesk/grants): kind connector, through the
// evalconnect provider to its evaldesk toolkit, that catalog entry, and its server, sign-in, API and API base all the
// connector's own origin (PLANQUE_EVAL_CONNECTOR_URL), for one of that connector's tenants
// (PLANQUE_EVAL_CONNECTOR_TENANTS). Every value is required as the route sets it, so a grant that differs in any one
// (another server, address, entry, kind, provider, toolkit or tenant) never is; and the connector and its tenants are
// planque's settings, never a request's: with either unset, no grant is it.
func (s *Server) evalConnectDesk(g *Grant) bool {
	c, _ := s.Connectors[evalconnect.ProviderID].(*evalconnect.Client)
	if c == nil || c.Base == "" || g == nil || g.Tenant == "" || !s.GatedConnectors[evalconnect.ProviderID][g.Tenant] {
		return false
	}
	q, base := g.Request, c.Platform().URL
	if q.Kind != "connector" || q.Connector == nil || q.Connector.Provider != evalconnect.ProviderID || q.Connector.Toolkit != evalconnect.Toolkit {
		return false
	}
	if q.CatalogEntry != "connector:"+evalconnect.ProviderID+":"+evalconnect.Toolkit {
		return false
	}
	return q.Server == base && q.SignInAt == base && q.API != nil && q.API.URL == base && q.API.Base == base && q.API.SourceKind == "connector"
}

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
