package planque

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/store"
)

// sharedSignIn is another live grant on a connection's sign-in, as the
// connection's row shows it: its id and its taf, never a token reference.
type sharedSignIn struct {
	Grant string `json:"grant"`
	// Agent and Taf are the taf the other grant is for: its id and its name
	// for people, as the grant's request names them.
	Agent string `json:"agent,omitempty"`
	Taf   string `json:"taf,omitempty"`
}

// sharesSignIn: o is another live grant on g's sign-in, as removal reads
// it (signInUsers): one that reuses the same token, or for a provider's app
// one that may be on the same vendor account. A disconnected or failed grant
// uses nothing; a pending one counts.
func sharesSignIn(g, o *Grant) bool {
	if o.ID == g.ID || o.Status == StatusDisconnected || o.Status == StatusFailed {
		return false
	}
	return sameSignIn(g, o) || mayShareVendorAccount(g, o)
}

// sharedSignInsOf are the grants among all that share g's sign-in, as its
// row shows them: an empty list, never nil, when none does.
func sharedSignInsOf(g *Grant, all []*Grant) []sharedSignIn {
	out := []sharedSignIn{}
	for _, o := range all {
		if sharesSignIn(g, o) {
			out = append(out, sharedSignIn{Grant: o.ID, Agent: o.Request.Agent, Taf: label(o.Request.AgentName)})
		}
	}
	return out
}

// accountGrants reads every grant of the account, the ended ones too: a read that grows for good, so only for what is about
// them all (an account's deletion).
func (s *Server) accountGrants(ctx context.Context, tenant string) ([]*Grant, error) {
	items, err := s.KV.Query(ctx, tenantPK(tenant), "GRANT#")
	if err != nil {
		return nil, err
	}
	out := make([]*Grant, 0, len(items))
	for _, it := range items {
		var o Grant
		if json.Unmarshal(it.Doc, &o) != nil {
			continue
		}
		out = append(out, &o)
	}
	return out, nil
}

// livingGrants are the account's grants that aren't ended or failed, each read from its own record: what decides whether a
// sign-in may be revoked, so none may be missing and none may read as it was. It stays flat as ended grants grow. The live index
// is kept in the same write as each record, and is a moment behind; the live rows are written right after it, and are read
// consistently. A grant is in one of them whichever moment this comes at.
func (s *Server) livingGrants(ctx context.Context, tenant string) ([]*Grant, error) {
	var items []store.Item
	var err error
	if !s.LiveIndex {
		items, err = s.liveGrants(ctx, tenant)
	} else if _, ok, gerr := s.KV.Get(ctx, tenantPK(tenant), skLiveIndexedGSI); gerr != nil {
		return nil, gerr
	} else if !ok {
		items, err = s.indexGrants(ctx, tenant)
	} else {
		items, err = s.livingRecords(ctx, tenant)
	}
	if err != nil {
		return nil, err
	}
	out := make([]*Grant, 0, len(items))
	for _, it := range items {
		var g Grant
		if err := json.Unmarshal(it.Doc, &g); err != nil {
			return nil, err // one that can't be read may be the one that uses it
		}
		if g.live() {
			out = append(out, &g)
		}
	}
	return out, nil
}

func (s *Server) livingRecords(ctx context.Context, tenant string) ([]store.Item, error) {
	var indexed, rows []store.Item
	if err := store.SideBySide(2, func(i int) (err error) {
		if i == 0 {
			indexed, err = s.KV.QueryLiveKeys(ctx, tenant)
		} else {
			rows, err = s.KV.QueryKeys(ctx, tenantPK(tenant), "LIVE#")
		}
		return err
	}); err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, it := range indexed {
		if id, ok := strings.CutPrefix(it.SK, "GRANT#"); ok && it.PK == tenantPK(tenant) {
			ids[id] = true
		}
	}
	for _, it := range rows {
		ids[strings.TrimPrefix(it.SK, "LIVE#")] = true
	}
	all := slices.Sorted(maps.Keys(ids))
	items := make([]store.Item, len(all))
	if err := store.SideBySide(len(all), func(i int) (err error) {
		items[i], _, err = s.KV.Get(ctx, tenantPK(tenant), skGrant(all[i]))
		return err
	}); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(items, func(it store.Item) bool { return it.SK == "" }), nil // deleted since
}
