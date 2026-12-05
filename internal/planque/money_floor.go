package planque

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/connector"
)

// The money floor, on every route that isn't a managed one: a vendor's own
// MCP server, a custom connector and an API-key grant. A managed app's tools
// are held earlier, in connector.Tool.Validate; on these routes the server
// lists what it likes, so planque reads each tool here, one rule for every
// vendor:
//
//   - A tool that moves money (connector.MovesMoney over its name and each
//     operation it's fixed to: PostPayouts narrows a broad write to a payout)
//     is served only on an account on K4 (PLANQUE_K4), where KIFF keeps money
//     closed until a Card opens it, and only with a declared amount
//     (amount_argument or amount_lookup), so KIFF counts it against the
//     Card's limits. Off K4 it's never listed, asked for or sent.
//   - A broad tool, whose input picks the operation, path or method it calls,
//     isn't read by its name: unless a fixed argument narrows it, it's held.
//   - A bank's own approval is never served, on any route (bankApproval).
//
// A host with planque's own reviewed list of what's served (Qonto's
// qontoServed) keeps that list: it was read tool by tool, and prepares a
// transfer only for the bank's own approval to finish.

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

// movesMoney says t moves money: its name, or any fixed string value (the
// operation a broad tool is narrowed to), read on its own, so a read
// narrowed to a read (stripe_api_read fixed to GetCharges) stays a read.
func movesMoney(t ToolRequest) bool {
	if connector.MovesMoney(connector.SplitWords(t.Tool)) {
		return true
	}
	for _, raw := range t.Fixed {
		var v string
		if json.Unmarshal(raw, &v) == nil && connector.MovesMoney(connector.SplitWords(v)) {
			return true
		}
	}
	return false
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
		return ""
	}
	if broadOpen(t, schema) {
		return t.Tool + " picks the operation it calls, and nothing fixes one, so planque can't say what it does: it's held. Narrow it to one operation"
	}
	if !movesMoney(t) {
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
			return &toolRefusal{Code: refToolNotServed, Tool: refTool(t), Field: field, Want: "a tool that doesn't move money, or one narrowed with a declared amount on a K4 account", Msg: why}
		}
	}
	return nil
}

// listedMoney says a tool a server lists, by its name alone, moves money: off
// K4 it's never listed on a route the floor reads.
func (s *Server) listedMoney(tenant, server, name string) bool {
	return !reviewedHost(server) && !s.K4For(tenant) && connector.MovesMoney(connector.SplitWords(name))
}
