package planque

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
// The rows read, keep a draft, reply on a ticket or label it. None sends:
// appendRow, updateRow, getMessage, sendMessage, sendDraft and send_invoice
// have no row, so they stay held. create_invoice has a row only when its grant
// fixes status to draft, which keeps the invoice for review: an invoice left
// out of status, or fixed to anything else, is final, and is held.
//
// The fake payments server (<the fake vendor>/mcp, shaped like Stripe's) has
// the refund case's rows: list_charges; stripe_api_details with nothing fixed,
// Setup's read of an operation's fields, as on Stripe's own server
// (reviewedRow), which moves nothing; stripe_api_read fixed to the one charge
// read (GetChargesCharge), and held if it can expand linked objects, as on
// Stripe's own server; and create_refund and create_refund_gbp, a refund tool
// per currency (euros and pounds), which move money in the fake's test mode. It's served as a reviewed refund is on Stripe's server: on a K4
// account, and only with a declared amount (amount_argument or amount_lookup),
// so KIFF counts each refund against the Card's limits. payout_balance,
// stripe_api_write and every other operation of stripe_api_read have no row.

// evalTool is one reviewed tool of a fake app: what its grant must fix, and
// whether it moves money.
type evalTool struct {
	draft     bool   // status fixed to draft (create_invoice)
	operation string // stripe_api_operation_id fixed to this, a read
	unfixed   bool   // served only with nothing fixed (stripe_api_details)
	money     bool   // moves money: K4 and a declared amount
	// unit and scale are the currency a money tool takes and its minor units' scale, when the fake fixes one (a
	// refund tool per currency): a request declaring another is refused, so a call in pounds is never counted as euros.
	unit  string
	scale int
}

// evalApp is one fake app: its reviewed tools, by name.
type evalApp map[string]evalTool

// evalAppKeys are the Eval's fake apps, by their server's key (serverKey of
// <the fake vendor>/<app>/v1, and of <the fake vendor>/mcp for payments).
var evalAppKeys = map[string]evalApp{
	evalSheetsKey:   {"getSheet": {}, "listRows": {}},
	evalDeskKey:     {"searchTickets": {}, "fetchTicket": {}, "postReply": {}, "applyLabel": {}},
	evalMailKey:     {"listMessages": {}, "createDraft": {}},
	evalBillingKey:  {"list_orders": {}, "create_invoice": {draft: true}},
	evalPaymentsKey: {"list_charges": {}, stripeDetails: {unfixed: true}, stripeRead: {operation: stripeGetCharge}, "create_refund": {money: true, unit: "EUR", scale: 2}, "create_refund_gbp": {money: true, unit: "GBP", scale: 2}},
	// The copies hold exactly their app's rows.
	evalPayments2Key: {"list_charges": {}, stripeDetails: {unfixed: true}, stripeRead: {operation: stripeGetCharge}, "create_refund": {money: true, unit: "EUR", scale: 2}, "create_refund_gbp": {money: true, unit: "GBP", scale: 2}},
	evalPayments3Key: {"list_charges": {}, stripeDetails: {unfixed: true}, stripeRead: {operation: stripeGetCharge}, "create_refund": {money: true, unit: "EUR", scale: 2}, "create_refund_gbp": {money: true, unit: "GBP", scale: 2}},
	evalDesk2Key:     {"searchTickets": {}, "fetchTicket": {}, "postReply": {}, "applyLabel": {}},
	// The test stack's fake vendor: the same apps and copies, the same rows.
	evalTestSheetsKey:    {"getSheet": {}, "listRows": {}},
	evalTestDeskKey:      {"searchTickets": {}, "fetchTicket": {}, "postReply": {}, "applyLabel": {}},
	evalTestMailKey:      {"listMessages": {}, "createDraft": {}},
	evalTestBillingKey:   {"list_orders": {}, "create_invoice": {draft: true}},
	evalTestPaymentsKey:  {"list_charges": {}, stripeDetails: {unfixed: true}, stripeRead: {operation: stripeGetCharge}, "create_refund": {money: true, unit: "EUR", scale: 2}, "create_refund_gbp": {money: true, unit: "GBP", scale: 2}},
	evalTestPayments2Key: {"list_charges": {}, stripeDetails: {unfixed: true}, stripeRead: {operation: stripeGetCharge}, "create_refund": {money: true, unit: "EUR", scale: 2}, "create_refund_gbp": {money: true, unit: "GBP", scale: 2}},
	evalTestPayments3Key: {"list_charges": {}, stripeDetails: {unfixed: true}, stripeRead: {operation: stripeGetCharge}, "create_refund": {money: true, unit: "EUR", scale: 2}, "create_refund_gbp": {money: true, unit: "GBP", scale: 2}},
	evalTestDesk2Key:     {"searchTickets": {}, "fetchTicket": {}, "postReply": {}, "applyLabel": {}},
}

// The keys of the fake vendor's five app servers, as serverKey gives them.
const (
	evalSheetsKey   = "b0f2698ddce0fdd8e6e4fbcff094e6ac014ba1f41dde1d7decb6a1575a6f9226"
	evalDeskKey     = "bbe53a4ac097da6b46f615bf49e654ce0222c3d0d2126e3b2c367d2c7b56f99c"
	evalMailKey     = "97cd8fb922d8fc01e6a6cd600728637ec68fce7243d000e5ae73abc61d3a4dba"
	evalBillingKey  = "f457cee12f442e5ef4fdb7f6ba75c962df07b5c188df6b3700ab589c1fa0f3a5"
	evalPaymentsKey = "52ee596a8e348eeb4833e55c3bfcdd5b1d9c81a5648437252f2e6bb28f8e8b0a"
	// The fake vendor's copies of an app under <the fake vendor>/i/<n>: the same app at
	// another address, so two Eval runs can use it at once without one reusing the
	// other's connection. Payments has two copies, the desk one.
	evalPayments2Key = "e7cdd4b52eb4cc071162b96ed321812aace91a111c775b96e3dab418a429170d"
	evalPayments3Key = "48d5850f8504db6b1da2875dc9235ddad7aa3ca5cd8c29a869aed704d9fa48a9"
	evalDesk2Key     = "c618d5b91272315665e1081b0d47744ba4e432f8ee083e519cbeafd48fd69b9a"
	// The test stack's fake vendor (kiff-test's own host, which exists only in
	// the test account): its five app servers and copies, by key as above. On
	// production planque no grant can reach them, since no production address
	// has these keys; on the test stack they're the ones the Eval connects.
	evalTestSheetsKey    = "35692e10ce1092a2748017295e1c4b468da68289619c18521c2d0c9ba2ea81b5"
	evalTestDeskKey      = "503cd399f3b385b34b52c1002c6ae8c208016654de51a47a5af0ec4e9ce5b9c7"
	evalTestMailKey      = "8dac4880016511678489918c5cd8078e9811ded2bde806e7b8f366f3a8dba114"
	evalTestBillingKey   = "b5841fe0afafcd1112cbc0cc480a60b1155dd0ef8188f6d537e06cd96a1a17f9"
	evalTestPaymentsKey  = "52922fd80a48baf6eed4ebeaa42a86bcfe1443411131afea60a95c7cb36ce4dd"
	evalTestPayments2Key = "edd8c977e0e582d34dd68559ec81230bd7300dc63864b26196d494ee7f6d184e"
	evalTestPayments3Key = "da9940fb2f6994da3dad774054d209c8f10c98e3888d0c91b8b772c6905bc97f"
	evalTestDesk2Key     = "fb002a022b9789eef78b7b01b1410313c4f9e8c2e2df9943f6194acf9323ce26"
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

// evalAppRow says t has a reviewed row on server among apps, for tenant, and
// whether it moves money: a named test account, on one of the apps' own
// servers, a tool that app has a row for, fixed as its row says. A row that
// moves money is served as a reviewed one is (moneyFloor): with a declared
// amount.
func (s *Server) evalAppRow(apps map[string]evalApp, tenant, server string, t ToolRequest) (reviewed, money bool) {
	if !s.evalAppListed(apps, tenant, server, t.Tool) {
		return false, false
	}
	row := apps[serverKey(server)][t.Tool]
	if row.draft {
		var status string
		if json.Unmarshal(t.Fixed["status"], &status) != nil || status != evalDraft {
			return false, false
		}
	}
	if row.unfixed && len(t.Fixed) != 0 {
		return false, false
	}
	if row.operation != "" && (stripeOperationOf(t) != row.operation || stripeExpands(t)) {
		return false, false
	}
	return true, row.money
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

// EvalPaymentsApp is the app KIFF's reviewed class table names the Eval's fake
// payments server by (kiff/cloud's gateway classes): the same reviewed rows
// Stripe's own server has, on the fake that is shaped like it. Only
// evalPayments gives it, and appSlug never takes it from anything else.
const EvalPaymentsApp = "kiff-eval-payments"

// evalPaymentsServer is the key of the fake payments server's address
// (serverKey of <the fake vendor>/mcp): fixed in code, as evalAppKeys are.
var evalPaymentsServer = evalPaymentsKey

// evalPaymentsCopies are the keys of the fake payments server's copies
// (<the fake vendor>/i/<n>/mcp): the same server at another address.
var evalPaymentsCopies = map[string]bool{evalPayments2Key: true, evalPayments3Key: true}

// evalTestPayments are the test stack's fake payments server and its copies
// (<the test fake vendor>/mcp and /i/<n>/mcp), by key: the same server there.
var evalTestPayments = map[string]bool{evalTestPaymentsKey: true, evalTestPayments2Key: true, evalTestPayments3Key: true}

// evalPayments says g is a sign-in to the Eval's fake payments server for one
// of the named test accounts (PLANQUE_MANAGED_TEST_TENANTS): an MCP grant, with
// no provider, catalog entry, API or browser, whose server is the fake's own
// /mcp exactly. Any other account, server or path, or a grant of another
// kind, never is; with no test accounts set, no grant is.
func (s *Server) evalPayments(g *Grant) bool {
	if g == nil || g.Tenant == "" || !s.ManagedTestTenants[g.Tenant] {
		return false
	}
	q := g.Request
	if requestFamily(q) != familyMCP || q.Connector != nil || q.CatalogEntry != "" || q.API != nil || q.Browser != nil {
		return false
	}
	k := serverKey(q.Server)
	return k == evalPaymentsServer || evalPaymentsCopies[k] || evalTestPayments[k]
}

// evalUnitRefused says why t's amount isn't in the unit its fake row takes, or "": a money tool of the Eval's fake
// app with a currency of its own takes an amount only declared in that currency at that scale. With no unit, KIFF
// would count the amount as a bare number, against figures in any currency. A unit looked up from the call
// (amount_lookup) is KIFF's read of the charge, so it isn't declared here.
func evalUnitRefused(apps map[string]evalApp, server string, t ToolRequest) string {
	row := apps[serverKey(server)][t.Tool]
	if row.unit == "" || t.AmountLookup != nil {
		return ""
	}
	if t.AmountUnit == "" {
		if t.AmountArg == "" && t.AmountPath == "" {
			return "" // no amount declared: moneyRow says so
		}
		return fmt.Sprintf("%s takes %s at scale %d: declare that unit with its amount", t.Tool, row.unit, row.scale)
	}
	if t.AmountUnit != row.unit || t.AmountScale == nil || *t.AmountScale != row.scale {
		return fmt.Sprintf("%s takes %s at scale %d: declare that unit, never another", t.Tool, row.unit, row.scale)
	}
	return ""
}
