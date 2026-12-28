package planque

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// An account that holds its person's own money, at a bank or a service like one, isn't connected through planque, by any way
// in and on any account, a test one included: not by its own server, a key, a registered app, a catalog entry, or the managed
// connector. What it reads is their bank's data, and its key can move what's in it, whatever tools are offered over it. A
// grant from before is approved for nothing and has no call sent; it can only be disconnected. Taking payments isn't this: a
// shop's checkout and Stripe are connected.
//
// A clinic's system that holds patients' health information is closed by the same ways, for a reason of its own: whether tafs
// takes such information at all isn't decided, and the privacy page says nothing of it.

// moneyAccounts are those services: each by its name, any other name the managed connector has for it, and the domains it
// answers on. Holds is what it holds, where that isn't its person's own money. One added here is added to managed_apps.json's "except" too, which is what the subprocessors page says.
var moneyAccounts = []struct {
	Name  string
	Apps  []string
	Hosts []string
	Holds string
}{
	{"Airwallex", nil, []string{"airwallex.com"}, ""},
	{"Alpaca", nil, []string{"alpaca.markets"}, ""},
	{"Brex", nil, []string{"brex.com", "brexapis.com"}, ""},
	{"Coinbase", []string{"coinbase_agents_mcp", "coinbase_wallet_mcp"}, []string{"coinbase.com"}, ""},
	{"Dwolla", nil, []string{"dwolla.com"}, ""},
	{"Mastercard Open Finance", nil, []string{"finicity.com"}, ""},
	{"Mercury", []string{"mercury_mcp"}, []string{"mercury.com"}, ""},
	{"Plaid", []string{"plaid_mcp"}, []string{"plaid.com"}, ""},
	{"Qonto", nil, []string{"qonto.com"}, ""},
	{"Ramp", []string{"ramp_mcp"}, []string{"ramp.com"}, ""},
	// The name of a firm that kept people's deposits, and of others: it stands here until it's read which of them the managed
	// connector lists.
	{"Synapse", nil, []string{"synapsefi.com"}, ""},
	{"Wise", nil, []string{"wise.com", "transferwise.com"}, ""},

	{"athenahealth", nil, []string{"athenahealth.com"}, healthInformation},
	{"Oracle Health", []string{"cerner"}, []string{"cerner.com"}, healthInformation},
}

// healthInformation is what a clinic's system holds, as its refusal says it.
const healthInformation = "a system that holds patients' health information"

// moneyAccountAt is the service a URL is on, by its domain or one under it, or "".
func moneyAccountAt(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, m := range moneyAccounts {
		if slices.ContainsFunc(m.Hosts, func(d string) bool { return h == d || strings.HasSuffix(h, "."+d) }) {
			return m.Name
		}
	}
	return ""
}

// moneyAccountNamed is the service an app or an entry is named for, however it's written, or "".
func moneyAccountNamed(app string) string { return moneyAccountNames[provedKey(app)] }

// moneyAccountNames are the services by each of their names, folded once: every row of an owner's list asks several times.
var moneyAccountNames = func() map[string]string {
	names := map[string]string{}
	for _, m := range moneyAccounts {
		for _, name := range append([]string{m.Name}, m.Apps...) {
			names[provedKey(name)] = m.Name
		}
	}
	return names
}()

// firstMoneyAccount is the first service any of the URLs is on, or "".
func firstMoneyAccount(urls ...string) string {
	for _, u := range urls {
		if name := moneyAccountAt(u); name != "" {
			return name
		}
	}
	return ""
}

// moneyAccountOf is the service a grant connects, or "": by its managed app, its server, its sign-in or its API's base.
func moneyAccountOf(g *Grant) string {
	if c := g.Request.Connector; c != nil {
		return moneyAccountNamed(c.Toolkit)
	}
	urls := []string{g.Request.Server, g.Vendor.Resource}
	if g.Request.API != nil {
		urls = append(urls, g.Request.API.Base)
	}
	return firstMoneyAccount(urls...)
}

// entryMoneyAccount is the service a catalog entry connects, or "": by its server, its API's base or any of its bases, or its
// registered application's server.
func (s *Server) entryMoneyAccount(e CatalogEntry) string {
	urls := []string{e.Server, s.Applications[e.Application].Server}
	if e.API != nil {
		urls = append(append(urls, e.API.Base, e.API.URL), e.API.Bases...)
	}
	return firstMoneyAccount(urls...)
}

// refusedMoneyAccount answers a request to connect the service named, and reports whether there was one.
func refusedMoneyAccount(w http.ResponseWriter, name string) bool {
	if name == "" {
		return false
	}
	writeCoded(w, http.StatusForbidden, CodeAppClosed, moneyAccountRefusal(name))
	return true
}

// moneyAccountRefusal is why the service named isn't connected, as a request and a search both say it.
func moneyAccountRefusal(name string) string {
	holds := "an account that holds its person's own money"
	for _, m := range moneyAccounts {
		if m.Name == name && m.Holds != "" {
			holds = m.Holds
		}
	}
	return name + " can't be connected through tafs: it's " + holds
}

// errMoneyAccount answers whoever would use the sign-in of a grant from before (accessToken, checkConnector): nothing is asked of
// the service with it, a list of its tools or a renewal included. Only a disconnect reads it, to give it back.
var errMoneyAccount = apiCoded{apiError{http.StatusForbidden, errAppClosed}, CodeAppClosed, ""}

// connects is a step that connects a grant asked for before: an approval, a key, a sign-in or its confirm, the first time or
// again. Each of them goes by here, so one to a money account is refused with nothing kept, sent or changed.
func (s *Server) connects(next func(http.ResponseWriter, *http.Request, signedRequest)) func(http.ResponseWriter, *http.Request, signedRequest) {
	return func(w http.ResponseWriter, r *http.Request, sr signedRequest) {
		g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
		if err != nil && !errors.Is(err, errNotFound) {
			s.fail(w, r, err)
			return
		}
		if err == nil && refusedMoneyAccount(w, moneyAccountOf(g)) {
			return
		}
		next(w, r, sr)
	}
}

// bankApprovals are the tools that approve or decline a request at a bank (a transfer, a card). Whatever server lists one,
// it's never served: that's the account holder's own act.
var bankApprovals = []string{"approve_request", "decline_request"}

func bankApproval(tool string) bool { return slices.Contains(bankApprovals, tool) }
