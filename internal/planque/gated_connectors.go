package planque

import (
	"sort"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/connector/evalconnect"
)

// A gated connector is reached only by the tenants named for it
// (Server.GatedConnectors): the Eval's fake managed connector (evalconnect,
// on with PLANQUE_EVAL_CONNECTOR_URL and PLANQUE_EVAL_CONNECTOR_TENANTS) is
// one. The gate holds at every entry: a new connection, the catalog and its
// search, an app's events, a connection's tools, calls and subscriptions
// (provider), each event arriving (connectorWebhook) and each one handed on
// (deliverEvent). Any other tenant is told there's no such provider, and an
// event for one is dropped and logged, never matched to a call.

// gated says providerID is a gated connector. The Eval's connector is gated
// whatever the map says: registered without its tenants, no one reaches it.
func (s *Server) gated(providerID string) bool {
	_, named := s.GatedConnectors[providerID]
	return named || providerID == evalconnect.ProviderID
}

// connectorOpenTo says tenant may reach providerID.
func (s *Server) connectorOpenTo(providerID, tenant string) bool {
	if !s.gated(providerID) {
		return true
	}
	return tenant != "" && s.GatedConnectors[providerID][tenant]
}

// connectorFor is providerID's connector for tenant: nil when there's none,
// or when it's gated and tenant isn't one of its tenants.
func (s *Server) connectorFor(providerID, tenant string) connector.Provider {
	p := s.Connectors[providerID]
	if p == nil || !s.connectorOpenTo(providerID, tenant) {
		return nil
	}
	return p
}

// openProviderIDs are the connectors every tenant reaches, sorted: the ones
// a read that names none picks from. A gated one is never a default.
func (s *Server) openProviderIDs() []string {
	ids := make([]string, 0, len(s.Connectors))
	for id := range s.Connectors {
		if !s.gated(id) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
