package planque

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// The money floor, on every route that isn't a managed one: a vendor's own
// MCP server, a custom connector and an API-key grant. A managed app's tools
// are held earlier, in connector.Tool.Validate; on these routes the server
// lists what it likes, and a tool's name says nothing planque can rely on
// (anyone can rename a tool), so the floor is default-deny:
//
//   - A tool is served only where planque has a reviewed row for it: Qonto's
//     qontoServed on Qonto's host, and on Stripe's own server the refund
//     connection's reviewed tools (stripeReviewed), each matched on its tool
//     and the operation it's fixed to. A reviewed row that moves money is
//     served only on an account KIFF keeps on K4 (PLANQUE_K4), and only with
//     a declared amount (amount_argument or amount_lookup), so KIFF counts it
//     against the Card's limits.
//   - Every other tool, reads included, is held: never listed, asked for or
//     sent. That's a bridge that fails closed, until KIFF asks on every call
//     of a tool without a reviewed row (its default-deny): on an account KIFF
//     marks so (PLANQUE_KIFF_DEFAULT_DENY) and keeps on K4, such a tool is
//     served with no declared amount, and KIFF asks on each call. Off K4, or
//     with no mark planque can read, it stays held.
//   - A broad tool, whose input picks the operation, path or method it calls,
//     is held unless a fixed argument narrows it, on every account.
//   - A bank's own approval is never served, on any route (bankApproval).

// K4For says KIFF keeps tenant on K4: every account (PLANQUE_K4=on), or the
// accounts it names (tenants:<id>[,<id>], KIFF_K4_TENANTS' ids).
func (s *Server) K4For(tenant string) bool {
	return s.K4All || s.K4Tenants[tenant]
}

// K4From reads PLANQUE_K4: "on" (every account), tenants:<id>[,<id>], or
// empty (none).
func K4From(v string) (bool, map[string]bool, error) {
	if strings.TrimSpace(v) == "on" {
		return true, map[string]bool{}, nil
	}
	tenants, err := ManagedTestTenantsFrom(v)
	if err != nil {
		return false, nil, fmt.Errorf("must be on, or tenants:<id>[,<id>]")
	}
	return false, tenants, nil
}

// reviewedHost says server has planque's own reviewed list of served tools.
func reviewedHost(server string) bool { return onHost(server, qontoHost) }

// stripeReviewed are the operations of the reviewed tools on Stripe's own
// server, by tool, and whether each moves money. stripe_api_details only
// describes an operation. The reads are each a GET in Stripe's own API
// (stripeReadRoutes in the tests holds each one's method and path), and act
// only in the connection's own account (callAccount):
//   - the refund connection's case reads (stripeRefundTools): the account,
//     one charge by id, and its refunds;
//   - a taf's own reads, each for a recipe that only reads Stripe: the
//     invoices (failed-card-payments: "once for each failed invoice", with
//     its link to pay; chase-overdue-invoices: "find my overdue invoices"),
//     and the payouts (payouts-matched-to-the-bank: "match each payout from
//     my payment provider"). An invoice names its customer and their email,
//     which the reminder is sent to; a payout names no person.
//
// A read a recipe doesn't call has no row, the customers and payment intents
// lists included: each carries the owner's customers' personal data, and
// gets a row only with a recipe that needs it.
var stripeReviewed = map[string]map[string]bool{
	stripeRead:  {stripeGetAccount: false, stripeGetCharge: false, stripeListRefunds: false, stripeListInvoices: false, stripeListPayouts: false},
	stripeWrite: {stripeRefund: true},
}

// stripeLinkReads are the reviewed Stripe reads whose answer hands out a
// link anyone can open with no sign-in, as KIFF's reviewed twin of each says
// (hands_out: link, asked on each call): an invoice's hosted_invoice_url and
// invoice_pdf, a charge's receipt_url. Each is served only on a K4 account,
// where KIFF decides each call; elsewhere no layer would ask before the link
// goes out, so it's held (linkRow). It only ever holds more than the row.
// The charge read's answer no longer carries its receipt_url (the cut,
// stripe_charge_read.go); it stays held here all the same until lifting
// that hold is decided on its own.
var stripeLinkReads = map[string]bool{stripeListInvoices: true, stripeGetCharge: true}

// linkRow says why a reviewed Stripe read that hands out a link isn't
// served for tenant, or "".
func (s *Server) linkRow(tenant string, t ToolRequest) string {
	if t.Tool != stripeRead || !stripeLinkReads[stripeOperationOf(t)] || s.K4For(tenant) {
		return ""
	}
	return t.Tool + " fixed to " + stripeOperationOf(t) + " answers a link anyone can open with no sign-in (an invoice's hosted page and PDF, a charge's receipt), and on this account nothing asks before it goes out: it's held"
}

// reviewedRow says planque has a reviewed row for t on server, other than
// Qonto's list (reviewedHost), and whether it moves money. A row is matched on
// the tool and the operation it's fixed to: the same tool fixed to another
// operation, or renamed, has none.
//
// It checks Stripe's real server, never stripeAt, on purpose: a reviewed row
// is a reviewed row of that host alone, and a test's fake Stripe earns none.
// broadOpen takes isStripeServer because it only ever holds more. listedHeld
// does the same as this. Don't make one match the other.
func reviewedRow(server string, t ToolRequest) (reviewed, money bool) {
	if !sameServer(server, stripeServer) {
		return false, false
	}
	if t.Tool == stripeDetails {
		return len(t.Fixed) == 0, false
	}
	money, reviewed = stripeReviewed[t.Tool][stripeOperationOf(t)]
	if reviewed && stripeExpandHeld(t) {
		return false, false
	}
	return reviewed, money
}

// stripeExpand is Stripe's parameter that returns a linked object whole in
// place of its id: a balance transaction's charge, an invoice's customer.
// What a reviewed read returns is reviewed without it, so a read whose
// grant lets it be set, or fixes it, has no row (stripeExpands).
const stripeExpand = "expand"

// stripeExpandHeld says t is a reviewed Stripe read whose expand could
// return customers' data, and its grant can send it. The account read
// (GetAccountsAccount) is the one read left out: it reads the owner's own
// account, whose linked objects are the owner's too, and the refund
// connection's account read names expand only because a narrowed tool names
// one argument (stripeRefundTools).
func stripeExpandHeld(t ToolRequest) bool {
	return t.Tool == stripeRead && stripeOperationOf(t) != stripeGetAccount && stripeExpands(t)
}

// stripeExpands says t's grant can send Stripe's expand: an argument or a
// fixed value at a path with an expand step, or an object argument or fixed
// object that names expand at any depth.
func stripeExpands(t ToolRequest) bool {
	hasStep := func(path string) bool {
		parts, _ := pathParts(path)
		return slices.Contains(parts, stripeExpand) || strings.Contains(path, stripeExpand)
	}
	var names func(v any) bool
	names = func(v any) bool {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				if k == stripeExpand || names(e) {
					return true
				}
			}
		case []any:
			return slices.ContainsFunc(x, names)
		}
		return false
	}
	for p, raw := range t.Fixed {
		var v any
		if hasStep(p) || json.Unmarshal(raw, &v) != nil || names(v) {
			return true
		}
	}
	for _, a := range t.Arguments {
		var v any
		if hasStep(a.Path) || len(a.Schema) > 0 && (json.Unmarshal(a.Schema, &v) != nil || names(v)) {
			return true
		}
		// An object or array taken whole at the operation's fields, or above
		// them, could carry expand whatever its schema says.
		if (a.Type == "object" || a.Type == "array") && opensParams(a.Path) {
			return true
		}
	}
	return false
}

// opensParams says path is the operation's fields (narrowedParams) or
// holds them: an argument there sets them whole.
func opensParams(path string) bool {
	parts, _ := pathParts(path)
	return len(parts) <= 1 && (len(parts) == 0 || parts[0] == narrowedParams)
}

// KIFFDefaultDenyFor says KIFF asks on every call of a tool without a reviewed
// row on tenant's account (PLANQUE_KIFF_DEFAULT_DENY: KIFF's mark, set from
// KIFF's own setting as PLANQUE_K4 is).
func (s *Server) KIFFDefaultDenyFor(tenant string) bool {
	return s.KIFFDenyAll || s.KIFFDenyTenants[tenant]
}

// KIFFDefaultDenyFrom reads PLANQUE_KIFF_DEFAULT_DENY: "on" (every account),
// tenants:<id>[,<id>], or empty. A value it can't read marks no account, so
// the floor stays held (ok is false, and the caller logs it): planque never
// starts serving on a mark it couldn't read.
func KIFFDefaultDenyFrom(v string) (all bool, tenants map[string]bool, ok bool) {
	if strings.TrimSpace(v) == "" {
		return false, map[string]bool{}, true
	}
	all, tenants, err := K4From(v)
	if err != nil {
		return false, map[string]bool{}, false
	}
	return all, tenants, true
}

// opShaped are argument names that pick what a broad tool calls: an
// operation, an action, another tool, a function, a command or a GraphQL
// mutation. A query isn't one: every search tool takes one.
var opShaped = map[string]bool{"operation": true, "operation_id": true, "operationid": true, "op": true, "action_id": true,
	"action": true, "tool": true, "tool_slug": true, "tool_name": true, "function": true, "command": true, "mutation": true}
var methodShaped = map[string]bool{"method": true, "http_method": true, "verb": true}
var pathShaped = map[string]bool{"path": true, "url": true, "endpoint": true, "uri": true, "route": true}

// broadOpen says t, on server, picks the operation it calls and nothing
// fixes it, judged on schema, the vendor's own listing of t's input:
//   - on Stripe's own server, a describer's broad write (describe.go) not
//     narrowed to one operation; its broad read only reads, and its
//     describing tool only describes, by Stripe's own tools, so neither is
//     ever open there. Off Stripe's server a tool's name is
//     never read for this: its input decides, as for any tool;
//   - for any other tool, its input names its operation (opShaped), or both
//     a method and a path, and not every one of them is fixed. Every
//     property is read, at any depth and in every allOf, oneOf and anyOf
//     branch, and a name counts whole or as its last part
//     (stripe_api_operation_id is an operation, httpMethod a method, shop
//     none). One under an array, a map's values, or a schema that applies
//     only sometimes (if, then, else, not, dependentSchemas…) can't be
//     fixed, so it's open.
//
// A schema planque doesn't have, can't read, or that refers elsewhere
// ($ref) is open: planque can't say what the tool calls. A list of names
// can't be complete (a GraphQL query carries mutations too): on an account
// KIFF marks, every call of a tool with no reviewed row is asked anyway, and
// this only holds more.
func broadOpen(onStripe bool, t ToolRequest, schema json.RawMessage) bool {
	if onStripe {
		for _, d := range describers {
			if d.Tool == t.Tool || slices.Contains(d.Reads, t.Tool) {
				return false
			}
			if slices.Contains(d.Writes, t.Tool) {
				_, _, _, ok := narrowedTo(t)
				return !ok
			}
		}
	}
	var sc shapeScan
	sc.fixed = t.Fixed
	sc.walk(schema, "", false, 0)
	return sc.unreadable || sc.openOp || sc.takesMethod && sc.takesPath && (sc.openMethod || sc.openPath)
}

// isStripeServer says server is Stripe's own MCP server, where its
// describer's tools are Stripe's (broadOpen). stripeAt stands in for it in
// tests, which run a fake Stripe; it's never set otherwise.
func (s *Server) isStripeServer(server string) bool {
	if s.stripeAt != "" {
		return sameServer(server, s.stripeAt)
	}
	return sameServer(server, stripeServer)
}

// shapeScan is what a walk of a tool's input found.
type shapeScan struct {
	fixed                          map[string]json.RawMessage
	unreadable                     bool
	openOp, takesMethod, takesPath bool
	openMethod, openPath           bool
}

// shaped says name is one of set, whole or as its last part. The part
// starts after a separator (http_method, http-method) or at a camelCase
// boundary in the name as written (httpMethod, HTTPMethod, apiPath): an
// upper-case letter after one that isn't, or the last capital of a run
// that a lower-case letter follows. A word that merely ends in one (shop,
// transaction, adverb) isn't one.
func shaped(set map[string]bool, name string) bool {
	key := strings.ToLower(name)
	for w := range set {
		if !strings.HasSuffix(key, w) {
			continue
		}
		i := len(key) - len(w)
		if i == 0 || key[i-1] == '_' || key[i-1] == '-' {
			return true
		}
		if len(name) == len(key) && camelStart(name, i) {
			return true
		}
	}
	return false
}

// camelStart says a camelCase word starts at name[i] (i > 0).
func camelStart(name string, i int) bool {
	upper := func(b byte) bool { return 'A' <= b && b <= 'Z' }
	lower := func(b byte) bool { return 'a' <= b && b <= 'z' }
	if !upper(name[i]) {
		return false
	}
	return !upper(name[i-1]) || i+1 < len(name) && lower(name[i+1])
}

// pinned says path, or an object it's in, is fixed.
func (sc *shapeScan) pinned(path string) bool {
	for p := path; p != ""; {
		if _, ok := sc.fixed[p]; ok {
			return true
		}
		i := strings.LastIndexByte(p, '.')
		if i < 0 {
			break
		}
		p = p[:i]
	}
	return false
}

func (sc *shapeScan) walk(raw json.RawMessage, path string, loose bool, depth int) {
	if sc.unreadable {
		return
	}
	if depth > 32 {
		sc.unreadable = true
		return
	}
	var node map[string]json.RawMessage
	if err := json.Unmarshal(raw, &node); err != nil || node == nil {
		var b bool
		if depth > 0 && json.Unmarshal(raw, &b) == nil {
			return // a boolean schema names no property
		}
		sc.unreadable = true
		return
	}
	for _, k := range []string{"$ref", "$dynamicRef", "$recursiveRef"} {
		if _, ok := node[k]; ok {
			sc.unreadable = true
			return
		}
	}
	if props, ok := node["properties"]; ok {
		var m map[string]json.RawMessage
		if json.Unmarshal(props, &m) != nil {
			sc.unreadable = true
			return
		}
		for name, child := range m {
			at := name
			if path != "" {
				at = path + "." + name
			}
			open := loose || !sc.pinned(at)
			switch {
			case shaped(opShaped, name):
				sc.openOp = sc.openOp || open
			case shaped(methodShaped, name):
				sc.takesMethod, sc.openMethod = true, sc.openMethod || open
			case shaped(pathShaped, name):
				sc.takesPath, sc.openPath = true, sc.openPath || open
			}
			sc.walk(child, at, loose, depth+1)
		}
	}
	for _, k := range []string{"allOf", "oneOf", "anyOf"} {
		if branches, ok := node[k]; ok {
			var list []json.RawMessage
			if json.Unmarshal(branches, &list) != nil {
				sc.unreadable = true
				return
			}
			for _, b := range list {
				sc.walk(b, path, loose, depth+1)
			}
		}
	}
	for _, k := range []string{"items", "additionalProperties", "prefixItems"} {
		if child, ok := node[k]; ok {
			var list []json.RawMessage
			if json.Unmarshal(child, &list) == nil {
				for _, b := range list {
					sc.walk(b, path, true, depth+1)
				}
				continue
			}
			sc.walk(child, path, true, depth+1)
		}
	}
	// A schema under these applies only sometimes (if, then, else,
	// dependentSchemas, dependencies), to some items (contains), to what
	// the rest leaves (unevaluated…), or the other way round (not): a name
	// under one is open whatever is fixed.
	for _, k := range []string{"if", "then", "else", "not", "contains", "unevaluatedProperties", "unevaluatedItems", "additionalItems", "propertyNames"} {
		if child, ok := node[k]; ok {
			sc.walk(child, path, true, depth+1)
		}
	}
	for _, k := range []string{"patternProperties", "dependentSchemas", "dependencies"} {
		pp, ok := node[k]
		if !ok {
			continue
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(pp, &m) != nil {
			sc.unreadable = true
			return
		}
		for _, child := range m {
			var names []string
			if k == "dependencies" && json.Unmarshal(child, &names) == nil {
				continue // a list of property names, not a schema
			}
			sc.walk(child, path, true, depth+1)
		}
	}
}

// moneyFloor says why t isn't served on a route that isn't managed, for
// tenant on server, or "". schema is the tool's input as the server listed
// it; listed false says nothing has listed the server yet (a request before
// its sign-in), so whether t is broad waits for the listing: nothing is
// served or sent before it, and both check again.
func (s *Server) moneyFloor(tenant, server string, t ToolRequest, schema json.RawMessage, listed bool) string {
	if reviewedHost(server) {
		return "" // Qonto's own reviewed list (qonto_tools.go)
	}
	if sameServer(server, stripeServer) && stripeExpandHeld(t) {
		if _, ok := stripeReviewed[stripeRead][stripeOperationOf(t)]; ok {
			return t.Tool + " lets Stripe expand linked objects (" + stripeExpand + "), which can carry customers' personal data its reviewed row doesn't: leave " + stripeExpand + " out"
		}
	}
	if reviewed, money := reviewedRow(server, t); reviewed {
		if why := s.linkRow(tenant, t); why != "" {
			return why
		}
		return s.moneyRow(tenant, t, money)
	}
	if reviewed, money := s.evalAppRow(evalAppKeys, tenant, server, t); reviewed {
		return s.moneyRow(tenant, t, money) // the Eval's own fake app, for a named test account (eval_apps.go)
	}
	if listed && broadOpen(s.isStripeServer(server), t, schema) {
		return t.Tool + " picks the operation it calls, and nothing fixes one, so planque can't say what it does: it's held. Narrow it to one operation"
	}
	if s.K4For(tenant) && s.KIFFDefaultDenyFor(tenant) {
		return "" // KIFF asks on each of its calls
	}
	return t.Tool + " has no reviewed row on this server, so planque can't say what it does: it's held. On a vendor's own server, a custom connector or an API key, planque serves only reviewed tools for now"
}

// moneyRow says why a reviewed row isn't served for tenant, or "": one that
// moves money is served only on K4, with a declared amount, so KIFF counts it
// against the Card's limits.
func (s *Server) moneyRow(tenant string, t ToolRequest, money bool) string {
	if !money {
		return ""
	}
	if !s.K4For(tenant) {
		return t.Tool + " moves money, and on this account planque serves no tool that moves money on a vendor's own server, a custom connector or an API key"
	}
	if t.AmountArg == "" && t.AmountLookup == nil {
		return t.Tool + " moves money with no declared amount (amount_argument or amount_lookup), so KIFF couldn't count it against the Card's limits: it's held"
	}
	return ""
}

// floorRoute says g's tools are read by the money floor: neither a managed
// app's nor planque's own browser.
func floorRoute(g *Grant) bool {
	return g.Request.Connector == nil && g.Request.Kind != KindBrowser
}

// servedTool says planque serves t, one of g's tools: served on g's server
// (qonto_tools.go), and through the money floor where g's route takes it.
func (s *Server) servedTool(g *Grant, t GrantedTool) bool {
	if !s.served(g.Tenant, g.Request.Server, t.Tool) {
		return false
	}
	if !floorRoute(g) || t.Connector != nil {
		return true
	}
	return s.moneyFloor(g.Tenant, g.Request.Server, t.ToolRequest, vendorSchema(g, t), true) == ""
}

// vendorSchema is t's input as g's server lists it: g's stored listing,
// else what t keeps of it. A narrowed tool's own schema names only what the
// agent may set, never what's fixed, so it can't say what the vendor's call
// takes: nil then, which the floor holds.
func vendorSchema(g *Grant, t GrantedTool) json.RawMessage {
	if i := slices.IndexFunc(g.Catalog, func(c CatalogTool) bool { return c.Name == t.Tool }); i >= 0 {
		return g.Catalog[i].InputSchema
	}
	if len(t.VendorInputSchema) > 0 {
		return t.VendorInputSchema
	}
	if !t.narrowed() {
		return t.InputSchema
	}
	return nil
}

// floorCheck refuses, before the owner sees anything, a requested tool the
// money floor holds.
func (s *Server) floorCheck(tenant, server string, tools []ToolRequest, field string, catalog []CatalogTool) *toolRefusal {
	for _, t := range tools {
		// A tool the listing doesn't have has no schema: held. With no
		// listing yet, it's judged once there is one.
		var schema json.RawMessage
		if i := slices.IndexFunc(catalog, func(c CatalogTool) bool { return c.Name == t.Tool }); i >= 0 {
			schema = catalog[i].InputSchema
		}
		if why := s.moneyFloor(tenant, server, t, schema, catalog != nil); why != "" {
			return &toolRefusal{Code: refToolNotServed, Tool: refTool(t), Field: field, Want: "a tool with a reviewed row on this server; one that moves money needs its declared amount, on a K4 account", Msg: why}
		}
	}
	return nil
}

// listedHeld says a tool a server lists by name is held whatever it's fixed
// to, so it's never listed: on a server with no reviewed rows, unless KIFF asks
// on each call there (moneyFloor). Like reviewedRow, it checks Stripe's real
// server, never stripeAt.
func (s *Server) listedHeld(tenant, server, name string) bool {
	if reviewedHost(server) || sameServer(server, stripeServer) && (name == stripeDetails || stripeReviewed[name] != nil) ||
		s.evalAppListed(evalAppKeys, tenant, server, name) {
		return false
	}
	return !(s.K4For(tenant) && s.KIFFDefaultDenyFor(tenant))
}
