package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"iter"
	"log/slog"
	"net/http"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/store"
)

// What a tool is, in its app's words and fields, is most of a connection's record, and one record holds the same definition
// at up to five places. An account can keep each once, as an item of its own, and its records then name it. This file is the
// one place that knows of it: whoever loads a grant (loadGrant, grantsOf) has it whole.

// definition is one tool's, where a record holds it.
type definition struct {
	place              string
	kept               **connector.Kept
	description        *string
	fields, vendorsOwn *json.RawMessage
}

// parts are those of a definition kept outside, each with its name and where its bytes go back.
func (d definition) parts() []part {
	k := *d.kept
	out := []part{{&k.Description, func(b []byte) { *d.description = string(b) }}, {&k.InputSchema, func(b []byte) { *d.fields = b }}}
	if d.vendorsOwn != nil {
		out = append(out, part{&k.VendorInputSchema, func(b []byte) { *d.vendorsOwn = b }})
	}
	return out
}

type part struct {
	name *string
	put  func([]byte)
}

// definitions are all that g's record holds, by place.
func (g *Grant) definitions() iter.Seq[definition] {
	return func(yield func(definition) bool) {
		vendors := func(place string, ts []connector.Tool) bool {
			for i := range ts {
				if !yield(definition{place, &ts[i].Kept, &ts[i].Description, &ts[i].InputSchema, nil}) {
					return false
				}
			}
			return true
		}
		granted := func(place string, ts []GrantedTool) bool {
			for i := range ts {
				t := &ts[i]
				if !yield(definition{place, &t.Kept, &t.Description, &t.InputSchema, &t.VendorInputSchema}) {
					return false
				}
				if c := t.Connector; c != nil && !yield(definition{place, &c.Kept, &c.Description, &c.InputSchema, nil}) {
					return false
				}
			}
			return true
		}
		if c := g.Request.Connector; c != nil && !vendors("request", c.Tools) {
			return
		}
		if c := g.Connector; c != nil && !vendors("account", c.Tools) {
			return
		}
		if !granted("tools", g.Tools) || !granted("pending", g.Pending) {
			return
		}
		for i := range g.Catalog {
			t := &g.Catalog[i]
			if !yield(definition{"catalog", &t.Kept, &t.Description, &t.InputSchema, nil}) {
				return
			}
		}
	}
}

// whole says that every definition of g is in it. One that isn't has no tool to call or to list, and gets no nearer to being used.
func (g *Grant) whole() bool {
	for d := range g.definitions() {
		if *d.kept != nil {
			return false
		}
	}
	return true
}

// errNotWhole answers whoever would take such a grant further: an approval, a sign-in, a confirm. It can still be ended.
var errNotWhole = apiCoded{apiError{http.StatusInternalServerError, "planque can't read what this connection's tools are. It's a fault of planque's: nothing was approved or connected"}, CodeDefinitionLost, ""}

func skDefinition(name string) string { return "DEFINITION#" + name }

func definitionName(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// definitionsAsked is how many definitions are read one by one; more are read as the account's all, in one query.
const definitionsAsked = 8

// putBack gives each of an account's grants the definitions its record names. They're looked for under pk, the key the
// records themselves were read at, and nowhere else. One that isn't there, or whose bytes aren't what its name says, leaves
// its name standing, so the grant isn't whole, and a save loses nothing of it.
func (s *Server) putBack(ctx context.Context, pk string, gs ...*Grant) error {
	var names []string
	seen := map[string]bool{}
	for _, g := range gs {
		for d := range g.definitions() {
			if *d.kept == nil {
				continue
			}
			for _, p := range d.parts() {
				if n := *p.name; n != "" && !seen[n] {
					seen[n] = true
					names = append(names, n)
				}
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	found, err := s.definitionsNamed(ctx, pk, names)
	if err != nil {
		return err
	}
	for _, g := range gs {
		missing := 0
		for d := range g.definitions() {
			if *d.kept == nil {
				continue
			}
			all := true
			for _, p := range d.parts() {
				if *p.name == "" {
					continue
				}
				b, ok := found[*p.name]
				if !ok {
					all = false
					missing++
					continue
				}
				p.put(b)
				*p.name = ""
			}
			if all {
				*d.kept = nil
			}
		}
		if missing > 0 {
			s.log().ErrorContext(ctx, "a tool's definition isn't there, or isn't what its name says", slog.String("grant", g.ID), slog.Int("missing", missing))
		}
	}
	return nil
}

// definitionsNamed are the bytes under each name in the account at pk, those alone that are what their name says.
func (s *Server) definitionsNamed(ctx context.Context, pk string, names []string) (map[string][]byte, error) {
	items := make([]store.Item, len(names))
	if len(names) > definitionsAsked {
		all, err := s.KV.Query(ctx, pk, skDefinition(""))
		if err != nil {
			return nil, err
		}
		items = all
	} else if err := sideBySide(len(names), func(i int) (err error) {
		items[i], _, err = s.KV.Get(ctx, pk, skDefinition(names[i]))
		return err
	}); err != nil {
		return nil, err
	}
	out := make(map[string][]byte, len(items))
	for _, it := range items {
		if n := definitionName(it.Doc); it.SK == skDefinition(n) {
			out[n] = it.Doc
		}
	}
	return out, nil
}
