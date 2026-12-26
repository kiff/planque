package planque

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/kiff/cloud/contract"

	"github.com/kiff/planque/internal/kiff"
)

// aFilledPart is a part of an operation's path that is one parameter and nothing beside it: each call fills it in.
var aFilledPart = regexp.MustCompile(`^\{[^{}]+\}$`)

// vendorCallOf is where t's calls go, for KIFF, which finds the reviewed row of a call by it. On a person's own key a tool is an
// operation of the vendor's description, and its name says nothing that holds: there it's the method and path that the
// description had when the grant was approved, at the grant's own address, as openapi's Request sends them. Where the vendor's own
// server makes the call, it's that server, its tool and the one operation the grant pins. nil wherever that isn't one call read
// one way by everybody: a managed app, a browser, a tool of a server's that pins none, a query in the path, a parameter that's a
// piece of a part, a path that somebody could tidy into another.
func vendorCallOf(g *Grant, t GrantedTool) *kiff.VendorCall {
	switch {
	case pinnedAPI(g) && !isTelegram(g):
		return apiCall(g.Request.API.Base, t.Method, t.Path)
	case g.Request.Server != "" && g.Request.API == nil && g.Request.Connector == nil && g.Request.Kind != KindBrowser:
		if _, op, _, ok := narrowedTo(t.ToolRequest); ok {
			return serverCall(g.Request.Server, t.Tool, op)
		}
	}
	return nil
}

// apiCall is a request of method to path at base, or nil.
func apiCall(base, method, path string) *kiff.VendorCall {
	at, ok := callBase(base)
	if !ok || !strings.HasPrefix(path, "/") {
		return nil
	}
	parts := strings.Split(path, "/")
	for i, p := range parts {
		switch {
		case aFilledPart.MatchString(p):
			parts[i] = contract.FilledPart
		case strings.ContainsAny(p, "{}"):
			return nil
		}
	}
	return oneCall(kiff.VendorCall{Method: method, Address: at + strings.Join(parts, "/")})
}

// serverCall is a call of server's own tool, told to run operation, or nil.
func serverCall(server, tool, operation string) *kiff.VendorCall {
	at, ok := callBase(server)
	if !ok {
		return nil
	}
	return oneCall(kiff.VendorCall{Address: at, Tool: tool, Operation: operation})
}

// oneCall is c, or nil where KIFF wouldn't read it as one call.
func oneCall(c kiff.VendorCall) *kiff.VendorCall {
	if c.Fault() != "" {
		return nil
	}
	return &c
}

// callBase is a base address as KIFF is told it: its host in lower case and its path as it's sent, with no slash at the end.
func callBase(base string) (string, bool) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", false
	}
	return hostAsSent(u) + u.EscapedPath(), true
}

// runsThere says that arguments sent to server's tool make the call c says: its one operation, and no other.
func runsThere(c *kiff.VendorCall, server, tool string, args json.RawMessage) bool {
	for _, d := range describers {
		if !slices.Contains(d.Writes, tool) && !slices.Contains(d.Reads, tool) {
			continue
		}
		var sent map[string]json.RawMessage
		var op string
		if json.Unmarshal(args, &sent) != nil || json.Unmarshal(sent[d.OpArg], &op) != nil {
			return false
		}
		call := serverCall(server, tool, op)
		return call != nil && *call == *c
	}
	return false
}

// goesTo says that a request of method to target is the call c says, part for part, with something in each part that's filled in.
func goesTo(c *kiff.VendorCall, method, target string) bool {
	u, err := url.Parse(target)
	if err != nil || method != c.Method {
		return false
	}
	return slices.EqualFunc(strings.Split(c.Address, "/"), strings.Split(hostAsSent(u)+u.EscapedPath(), "/"), func(said, sent string) bool {
		return said == sent || said == contract.FilledPart && sent != "" && sent != "." && sent != ".."
	})
}

// hostAsSent is u's host in lower case, with its port where that isn't https's own.
func hostAsSent(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && p != "443" {
		host += ":" + p
	}
	return host
}
