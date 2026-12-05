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

// stripeReviewed are the operations of the refund connection's reviewed
// tools on Stripe's own server (stripeRefundTools), by tool, and whether
// each moves money. stripe_api_details only describes an operation.
var stripeReviewed = map[string]map[string]bool{
	stripeRead:  {stripeGetAccount: false, stripeGetCharge: false, stripeListRefunds: false},
	stripeWrite: {stripeRefund: true},
}

// reviewedRow says planque has a reviewed row for t on server, other than
// Qonto's list (reviewedHost), and whether it moves money. A row is matched on
// the tool and the operation it's fixed to: the same tool fixed to another
// operation, or renamed, has none.
func reviewedRow(server string, t ToolRequest) (reviewed, money bool) {
	if !sameServer(server, stripeServer) {
		return false, false
	}
	if t.Tool == stripeDetails {
		return len(t.Fixed) == 0, false
	}
	money, reviewed = stripeReviewed[t.Tool][stripeOperationOf(t)]
	return reviewed, money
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

// broadOpen says t picks the operation it calls and nothing fixes it: a
// describer's broad write (describe.go) not narrowed to one operation, or a
// tool whose input names an operation, or both a method and a path, at the
// top level, with neither fixed. A describer's broad read only reads, by
// the vendor's own tool, so it's never open.
func broadOpen(t ToolRequest, schema json.RawMessage) bool {
	for _, d := range describers {
		if slices.Contains(d.Reads, t.Tool) {
			return false
		}
		if slices.Contains(d.Writes, t.Tool) {
			_, _, _, ok := narrowedTo(t)
			return !ok
		}
	}
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil {
		return false
	}
	open := func(set map[string]bool) bool {
		for name := range s.Properties {
			key := strings.ToLower(name)
			if set[key] {
				if _, fixed := t.Fixed[name]; !fixed {
					return true
				}
			}
		}
		return false
	}
	return open(opShaped) || (open(methodShaped) && open(pathShaped))
}

// moneyFloor says why t isn't served on a route that isn't managed, for
// tenant on server, or "". schema is the tool's input as the server listed it,
// when known.
func (s *Server) moneyFloor(tenant, server string, t ToolRequest, schema json.RawMessage) string {
	if reviewedHost(server) {
		return "" // Qonto's own reviewed list (qonto_tools.go)
	}
	if reviewed, money := reviewedRow(server, t); reviewed {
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
	if broadOpen(t, schema) {
		return t.Tool + " picks the operation it calls, and nothing fixes one, so planque can't say what it does: it's held. Narrow it to one operation"
	}
	if s.K4For(tenant) && s.KIFFDefaultDenyFor(tenant) {
		return "" // KIFF asks on each of its calls
	}
	return t.Tool + " has no reviewed row on this server, so planque can't say what it does: it's held. On a vendor's own server, a custom connector or an API key, planque serves only reviewed tools for now"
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
	return s.moneyFloor(g.Tenant, g.Request.Server, t.ToolRequest, t.InputSchema) == ""
}

// floorCheck refuses, before the owner sees anything, a requested tool the
// money floor holds.
func (s *Server) floorCheck(tenant, server string, tools []ToolRequest, field string, catalog []CatalogTool) *toolRefusal {
	for _, t := range tools {
		var schema json.RawMessage
		if i := slices.IndexFunc(catalog, func(c CatalogTool) bool { return c.Name == t.Tool }); i >= 0 {
			schema = catalog[i].InputSchema
		}
		if why := s.moneyFloor(tenant, server, t, schema); why != "" {
			return &toolRefusal{Code: refToolNotServed, Tool: refTool(t), Field: field, Want: "a tool with a reviewed row on this server; one that moves money needs its declared amount, on a K4 account", Msg: why}
		}
	}
	return nil
}

// listedHeld says a tool a server lists by name is held whatever it's fixed
// to, so it's never listed: on a server with no reviewed rows, unless KIFF asks
// on each call there (moneyFloor).
func (s *Server) listedHeld(tenant, server, name string) bool {
	if reviewedHost(server) || sameServer(server, stripeServer) && (name == stripeDetails || stripeReviewed[name] != nil) {
		return false
	}
	return !(s.K4For(tenant) && s.KIFFDefaultDenyFor(tenant))
}
