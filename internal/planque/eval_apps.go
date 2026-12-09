package planque

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
)

// The Eval's own fake apps (internal/fakes: a spreadsheet, a help desk, a
// mailbox and a billing API, each reached by its own API key) have reviewed
// rows on the money floor, so the Eval's setup can connect them. Each row is
// pinned to its app's own server and served only to the named test accounts
// (PLANQUE_MANAGED_TEST_TENANTS): on any other account, and on any other
// server, the same tools have no row and are held, as every tool without one
// is. A real account has no reason ever to reach these servers.
//
// A server is named here by its key (serverKey), never its address: the fake
// vendor's address stays out of this public code, and the key is fixed in
// code, never read from a setting, so no setting can move the reviewed set to
// another server.
//
// The rows read, keep a draft, reply on a ticket or label it. None sends or
// moves money: appendRow, updateRow, getMessage, sendMessage, sendDraft and
// send_invoice have no row, so they stay held. create_invoice has a row only
// when its grant fixes status to draft, which keeps the invoice for review: an
// invoice left out of status, or fixed to anything else, is final, and is held.

// evalApp is one fake app: its reviewed tools, and whether each needs status
// fixed to draft.
type evalApp map[string]bool

// evalAppKeys are the Eval's fake apps, by their server's key (serverKey of
// <the fake vendor>/<app>/v1).
var evalAppKeys = map[string]evalApp{
	evalSheetsKey:  {"getSheet": false, "listRows": false},
	evalDeskKey:    {"searchTickets": false, "fetchTicket": false, "postReply": false, "applyLabel": false},
	evalMailKey:    {"listMessages": false, "createDraft": false},
	evalBillingKey: {"list_orders": false, "create_invoice": true},
}

// The keys of the fake vendor's four app servers, as serverKey gives them.
const (
	evalSheetsKey  = "b0f2698ddce0fdd8e6e4fbcff094e6ac014ba1f41dde1d7decb6a1575a6f9226"
	evalDeskKey    = "bbe53a4ac097da6b46f615bf49e654ce0222c3d0d2126e3b2c367d2c7b56f99c"
	evalMailKey    = "97cd8fb922d8fc01e6a6cd600728637ec68fce7243d000e5ae73abc61d3a4dba"
	evalBillingKey = "f457cee12f442e5ef4fdb7f6ba75c962df07b5c188df6b3700ab589c1fa0f3a5"
)

// evalDraft is the only status create_invoice's row takes.
const evalDraft = "draft"

// serverKey is the SHA-256, in hex, of server written as sameServer reads it:
// the scheme and host in lower case, the port only if it isn't the scheme's
// default, the path without a trailing slash, and the query if there is one.
// Two addresses sameServer calls one server have one key. An address it can't
// read, or one with a user in it, has none.
func serverKey(server string) string {
	u, err := url.Parse(strings.TrimSpace(server))
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	s := strings.ToLower(u.Scheme) + "://" + hostKey(u) + strings.TrimSuffix(u.EscapedPath(), "/")
	if u.RawQuery != "" {
		s += "?" + u.RawQuery
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// evalAppRow says t has a reviewed row on server among apps, for tenant: a
// named test account, on one of the apps' own servers, a tool that app has a
// row for, and create_invoice only with status fixed to draft. None of them
// moves money.
func (s *Server) evalAppRow(apps map[string]evalApp, tenant, server string, t ToolRequest) bool {
	if !s.evalAppListed(apps, tenant, server, t.Tool) {
		return false
	}
	if !apps[serverKey(server)][t.Tool] {
		return true
	}
	var status string
	return json.Unmarshal(t.Fixed["status"], &status) == nil && status == evalDraft
}

// evalAppListed says a tool server lists by name has a row there for tenant,
// whatever it's fixed to: listed, as a reviewed Stripe tool is, and judged on
// what's fixed when it's asked for (evalAppRow).
func (s *Server) evalAppListed(apps map[string]evalApp, tenant, server, name string) bool {
	if !s.ManagedTestTenants[tenant] {
		return false
	}
	app, ok := apps[serverKey(server)]
	if !ok {
		return false
	}
	_, ok = app[name]
	return ok
}
