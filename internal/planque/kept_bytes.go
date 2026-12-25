package planque

import (
	"hash/maphash"
	"log/slog"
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
	at := map[string]*int{"request": &request, "account": &account, "tools": &tools, "pending": &pending, "catalog": &catalog}
	for _, g := range gs {
		for d := range g.definitions() {
			*at[d.place] += size(*d.description, string(*d.fields))
			if d.vendorsOwn != nil {
				*at[d.place] += size(string(*d.vendorsOwn))
			}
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
