package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"iter"
	"log/slog"
	"net/http"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/logerr"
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
		if o := g.SignedOutOf; o != nil && o.Connector != nil && !vendors("account", o.Connector.Tools) {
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

// keptOutside is g's record with each definition beside it, and named in it. Each stands in the account before the record that
// names it does, so a write cut short leaves one that nobody names, and never a name with nothing behind it. One that was
// found when the record was read stands there still: the save goes through only over that very record. g stays whole.
func (s *Server) keptOutside(ctx context.Context, g *Grant) (record json.RawMessage, named map[string]bool, err error) {
	whole, err := json.Marshal(g)
	if err != nil {
		return nil, nil, err
	}
	var out Grant
	if err := json.Unmarshal(whole, &out); err != nil {
		return nil, nil, err
	}
	var beside []store.Item
	named = map[string]bool{}
	name := func(b []byte) string {
		n := definitionName(b)
		if !named[n] {
			named[n] = true
			if !g.beside[n] {
				beside = append(beside, store.Item{PK: tenantPK(g.Tenant), SK: skDefinition(n), Doc: b, Ver: s.now().Unix()})
			}
		}
		return n
	}
	for d := range out.definitions() {
		k := *d.kept
		if k == nil {
			k = &connector.Kept{}
		}
		if *d.description != "" {
			k.Description, *d.description = name([]byte(*d.description)), ""
		}
		if held(*d.fields) {
			k.InputSchema, *d.fields = name(*d.fields), nil
		}
		if d.vendorsOwn != nil && held(*d.vendorsOwn) {
			k.VendorInputSchema, *d.vendorsOwn = name(*d.vendorsOwn), nil
		}
		if *k != (connector.Kept{}) {
			*d.kept = k
		}
	}
	if err := store.SideBySide(len(beside), func(i int) error { return s.KV.Put(ctx, beside[i], store.Cond{}) }); err != nil {
		return nil, nil, err
	}
	record, err = json.Marshal(&out)
	return record, named, err
}

func held(fields json.RawMessage) bool { return len(fields) > 0 && string(fields) != "null" }

// movedAtOnce is how many records from before one list writes again, each with its definitions beside it.
const movedAtOnce = 4

// moveOutside writes a few of gs again, whose records still hold their definitions. One that can't be written now is at a later
// list, and one that somebody changed meanwhile was written by that change.
func (s *Server) moveOutside(ctx context.Context, gs []*Grant) {
	var old []*Grant
	for _, g := range gs {
		if g.inside && g.whole() && len(old) < movedAtOnce {
			old = append(old, g)
		}
	}
	_ = store.SideBySide(len(old), func(i int) error {
		saved := *old[i]
		if err := s.saveGrant(ctx, &saved); err != nil {
			s.log().InfoContext(ctx, "a record's definitions not kept beside it yet", slog.String("grant", saved.ID), logerr.Err(err))
			return nil
		}
		*old[i] = saved
		return nil
	})
}

// unnamedKept is how long a definition stays after it was written, named or not: longer than any write that is on its way to
// name it.
const unnamedKept = 24 * time.Hour

const skDefinitionsSeen = "DEFINITIONSSEEN"

// dropUnnamed takes away, once a day for an account, each definition that no record of it names and that was written over a day
// ago: it says which app it was. A save that comes to name one writes it, and its time, anew.
func (s *Server) dropUnnamed(ctx context.Context, tenant string) error {
	pk, now := tenantPK(tenant), s.now()
	err := s.KV.Put(ctx, store.Item{PK: pk, SK: skDefinitionsSeen, Doc: []byte("{}"), Ver: 1, TTL: now.Add(unnamedKept).Unix()}, store.Cond{NotExists: true})
	if errors.Is(err, store.ErrCondition) {
		return nil
	} else if err != nil {
		return err
	}
	// The definitions first and the records after: one that a record comes to name in between was written anew by that save.
	all, err := s.KV.Query(ctx, pk, skDefinition(""))
	if err != nil {
		return err
	}
	named := map[string]bool{}
	for _, prefix := range []string{"GRANT#", "LIVE#"} {
		records, err := s.KV.Query(ctx, pk, prefix)
		if err != nil {
			return err
		}
		for _, it := range records {
			var g Grant
			if err := json.Unmarshal(it.Doc, &g); err != nil {
				return err // what it names isn't known, so nothing goes
			}
			for d := range g.definitions() {
				if *d.kept != nil {
					for _, p := range d.parts() {
						named[skDefinition(*p.name)] = true
					}
				}
			}
		}
	}
	for _, it := range all {
		if named[it.SK] || now.Sub(time.Unix(it.Ver, 0)) < unnamedKept {
			continue
		}
		// Gone from now on, for every reader, unless a save wrote it anew since.
		it.TTL = now.Unix() - 1
		if err := s.KV.Put(ctx, it, store.Cond{Ver: &it.Ver}); err != nil && !errors.Is(err, store.ErrCondition) {
			return err
		}
	}
	return nil
}

// putBack gives each of an account's grants the definitions its record names. They're looked for under pk, the key the
// records themselves were read at, and nowhere else. One that isn't there, or whose bytes aren't what its name says, leaves
// its name standing, so the grant isn't whole, and a save loses nothing of it.
func (s *Server) putBack(ctx context.Context, pk string, gs ...*Grant) error {
	return s.putBackAt(ctx, pk, nil, gs...)
}

// putBackAt is putBack for the definitions at the places named alone, read by their names, or at every place for none: the
// owner's list puts back what its rows show (rowsShow), and leaves the rest named, as stored.
func (s *Server) putBackAt(ctx context.Context, pk string, places map[string]bool, gs ...*Grant) error {
	at := func(d definition) bool { return places == nil || places[d.place] }
	var names []string
	seen := map[string]bool{}
	for _, g := range gs {
		g.inside, g.beside = false, map[string]bool{}
		for d := range g.definitions() {
			g.inside = g.inside || *d.description != "" || held(*d.fields) || d.vendorsOwn != nil && held(*d.vendorsOwn)
			if *d.kept == nil || !at(d) {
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
	read := s.definitionsNamed
	if len(gs) > 1 && places == nil {
		read = s.definitionsOfAll
	}
	found, err := read(ctx, pk, names)
	if err != nil {
		return err
	}
	for _, g := range gs {
		missing := 0
		for d := range g.definitions() {
			if *d.kept == nil || !at(d) {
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
				g.beside[*p.name], *p.name = true, ""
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

// definitionsNamed are the definitions under names in the account at pk, and no other: one connection's call never reads what the
// account's others are.
func (s *Server) definitionsNamed(ctx context.Context, pk string, names []string) (map[string][]byte, error) {
	sks := make([]string, len(names))
	for i, n := range names {
		sks[i] = skDefinition(n)
	}
	items, err := s.KV.GetAll(ctx, pk, sks)
	return asNamed(items), err
}

// definitionsOfAll are every definition of the account at pk, in one query: for a list, whose connections name most of them.
func (s *Server) definitionsOfAll(ctx context.Context, pk string, _ []string) (map[string][]byte, error) {
	items, err := s.KV.Query(ctx, pk, skDefinition(""))
	return asNamed(items), err
}

// asNamed are the bytes of items by name, those alone that are what their name says.
func asNamed(items []store.Item) map[string][]byte {
	out := make(map[string][]byte, len(items))
	for _, it := range items {
		if n := definitionName(it.Doc); it.SK == skDefinition(n) {
			out[n] = it.Doc
		}
	}
	return out
}
