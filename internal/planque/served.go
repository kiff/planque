package planque

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
)

// served drops from a server's list what planque never serves, so no catalog shows it and no connection grants it. The
// caller's list stays as the server sent it.
func served(listed []mcpTool) []mcpTool {
	return slices.DeleteFunc(slices.Clone(listed), func(t mcpTool) bool { return bankApproval(t.Name) })
}

// servedRule names the rule a server's tools are filtered by: the money floor's version, as the string it had while K4 and
// KIFF's mark were switches, so no catalog listed under it is listed again. A grant's stored catalog keeps it
// (Grant.CatalogRule), so a change to what's served reaches grants listed before it.
const servedRule = moneyFloorRule + ":k4:asks"

// moneyFloorRule is the money floor's version in a stored catalog's rule: a change to the floor changes it, so every stored
// catalog is listed again.
const moneyFloorRule = "floor2"

// toolsCheck refuses, before the owner sees anything, a requested tool planque never serves.
func toolsCheck(tools []ToolRequest, field string) *toolRefusal {
	var refused faults
	for _, t := range tools {
		if bankApproval(t.Tool) {
			refused.add(&toolRefusal{Code: refToolNotServed, Tool: t.Tool, Field: field, Want: "another of the app's tools",
				Msg: t.Tool + " is never served: approving or declining at a bank is its owner's own act; leave it out"})
		}
	}
	return refused.refusal()
}

// errNotServed is a vendor call planque refused to send.
var errNotServed = errors.New("planque never serves this tool, so it wasn't sent")

// callServed is every tools/call planque sends to a vendor's MCP server, the relay's, a describing tool's and a sign-in's
// account read alike: a tool it never serves is never sent, whoever asks.
func (s *Server) callServed(ctx context.Context, server, access, tool string, args json.RawMessage) (json.RawMessage, error) {
	if bankApproval(tool) {
		return nil, errNotServed
	}
	return s.MCP.CallTool(ctx, server, access, tool, args)
}

// onHost reports whether raw is a URL on host, whatever its scheme, port or path.
func onHost(raw, host string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && strings.EqualFold(u.Hostname(), host)
}
