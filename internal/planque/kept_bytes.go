package planque

import (
	"hash/maphash"
	"log/slog"

	"github.com/kiff/planque/internal/connector"
)

// keptBytes says, for a list's own log line, where its records' size lies: what tools are, in the vendor's words and fields,
// at each place of a record that holds it, how much of that is left with each kept once, and what a person signed and what
// happened. Sizes alone, and nobody's words.
func keptBytes(gs []*Grant) slog.Attr {
	var request, tools, pending, catalog, account, signed, events, once int
	seed, seen := maphash.MakeSeed(), map[uint64]bool{}
	size := func(definition ...string) (n int) {
		for _, d := range definition {
			n += len(d)
			if h := maphash.String(seed, d); !seen[h] {
				seen[h] = true
				once += len(d)
			}
		}
		return n
	}
	vendors := func(ts []connector.Tool) (n int) {
		for _, t := range ts {
			n += size(t.Description, string(t.InputSchema))
		}
		return n
	}
	granted := func(ts []GrantedTool) (n int) {
		for _, t := range ts {
			n += size(t.Description, string(t.InputSchema), string(t.VendorInputSchema))
			if t.Connector != nil {
				n += vendors([]connector.Tool{*t.Connector})
			}
		}
		return n
	}
	for _, g := range gs {
		if c := g.Request.Connector; c != nil {
			request += vendors(c.Tools)
		}
		if c := g.Connector; c != nil {
			account += vendors(c.Tools)
		}
		tools += granted(g.Tools)
		pending += granted(g.Pending)
		for _, t := range g.Catalog {
			catalog += size(t.Description, string(t.InputSchema))
		}
		for _, a := range []*Approval{g.Approval, g.SitesApproval} {
			if a != nil {
				signed += len(a.Body) + len(a.Message) + len(a.Text)
			}
		}
		for _, e := range g.Events {
			events += len(e.What)
		}
	}
	return slog.Group("kept", slog.Int("request", request), slog.Int("tools", tools), slog.Int("pending", pending), slog.Int("catalog", catalog),
		slog.Int("account", account), slog.Int("once", once), slog.Int("signed", signed), slog.Int("events", events))
}
