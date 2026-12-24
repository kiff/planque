package planque

import (
	"net/http"
)

// A proof test account (PLANQUE_PROOF_TEST_TENANTS: the same ids as KIFF's
// KIFF_PROOF_TEST_TENANTS, in the tenants:<id>[,<id>] form of
// PLANQUE_MANAGED_TEST_TENANTS, set at deploy and never kept in this
// repository) is run by a robot test user. It never moves real money:
// planque takes no live Stripe key for it, and pays nothing for any of its
// tafs (browse_pay). Unset, no account is one, and nothing changes.

// CodeTestTenant is what's refused on a proof test account: a live Stripe
// key, and every browse_pay.
const CodeTestTenant = "test_tenant"

// liveMoneyKey is the row key, given for g, is a live key of: a key that
// starts with no row's test prefix and is either a row's live key, given for
// any vendor (a Stripe sk_ or rk_ key), or any key to a row's own API
// (api.stripe.com). Nil for a key in test mode, or one no row names.
func liveMoneyKey(g *Grant, key string) *MoneyApp {
	if testKey(key) {
		return nil
	}
	if a := liveKeyApp(key); a != nil {
		return a
	}
	return moneyAppByAPI(g)
}

// testTenantKeyRefusal is why key isn't taken for g, on a proof test account,
// or "": a live key of a test_key_only app (money_apps.json), or any key to a
// refused app's API.
func (s *Server) testTenantKeyRefusal(g *Grant, key string) string {
	if !s.ProofTestTenants[g.Tenant] {
		return ""
	}
	if a := moneyAppByAPI(g); a != nil && a.TestAccount == moneyRefused {
		return a.refusedHere()
	}
	a := liveMoneyKey(g, key)
	if a == nil {
		return ""
	}
	if a.TestAccount == moneyRefused {
		return a.refusedHere()
	}
	return "this is a test account: it takes only a " + a.App + " key in test mode (" + orList(a.TestKeyPrefixes) + "), never a live one. Nothing was kept"
}

// On a proof test account, a test_key_only app (Stripe) connects only by an
// API-key grant to its own API, whose key testTenantKeyRefusal reads. Its
// other two ways carry a key planque never sees: the managed app (its key is
// typed on the connection platform's page) and a sign-in to its MCP server
// (mcp.stripe.com, whose mode is chosen per call). A refused app connects no
// way at all. Each is refused there, before anything is kept or started.

// testTenantManaged is the money app toolkit's managed connection is, on a
// proof test account, or nil.
func (s *Server) testTenantManaged(tenant, toolkit string) *MoneyApp {
	if !s.ProofTestTenants[tenant] {
		return nil
	}
	return moneyAppByToolkit(toolkit)
}

// testTenantSignIn is the money app a grant of kind to server signs in to on
// its own MCP host, on a proof test account, or nil.
func (s *Server) testTenantSignIn(tenant, kind, server string) *MoneyApp {
	if !s.ProofTestTenants[tenant] || kind == KindAPIKey || kind == KindBrowser {
		return nil
	}
	return moneyAppByServer(server)
}

// managedOK writes why a managed connection to toolkit isn't made for
// tenant, and reports whether it may be: a proof test account's money app
// (test_tenant), an account of somebody's own money, or an app the
// published list doesn't name.
func (s *Server) managedOK(w http.ResponseWriter, tenant, toolkit string) bool {
	if a := s.testTenantManaged(tenant, toolkit); a != nil {
		writeTestTenant(w, a.onlyByTestKey())
		return false
	}
	if refusedMoneyAccount(w, moneyAccountNamed(toolkit)) {
		return false
	}
	if !s.managedAllowed(tenant, toolkit) {
		writeErr(w, http.StatusForbidden, errNotDisclosed)
		return false
	}
	return true
}

func writeTestTenant(w http.ResponseWriter, why string) {
	writeJSON(w, http.StatusForbidden, map[string]string{"error": why, "code": CodeTestTenant})
}
