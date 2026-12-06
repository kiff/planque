package planque

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// pkKept holds one item per grant that ended while its sign-in was kept for
// another grant (a token it shared, or a provider's connected account), so
// the sweep revokes that sign-in once no live grant uses it. Two grants on
// one sign-in disconnected at once each see the other as live and keep it;
// without this, nothing would revoke it afterwards.
const pkKept = "KEPT"

func keptSK(tenant, id string) string { return tenant + "#" + id }

// markKept indexes g, which ended keeping its sign-in for another grant.
// The entry is harmless if g's own save then fails: the sweep acts only on a
// grant that has ended.
func (s *Server) markKept(ctx context.Context, g *Grant) error {
	it := store.Item{PK: pkKept, SK: keptSK(g.Tenant, g.ID), Doc: []byte("{}")}
	if err := s.KV.Put(ctx, it, store.Cond{}); err != nil {
		return fmt.Errorf("index the sign-in kept for another connection: %w", err)
	}
	return nil
}

// SweepKept revokes each kept sign-in no live grant uses any more, at the
// vendor or the connection provider, then drops it. A sign-in a live grant
// uses is never touched, and its entry waits for the next sweep. It returns
// how many sign-ins it revoked, and the first error; a failure keeps the
// entry for the next sweep.
func (s *Server) SweepKept(ctx context.Context) (int, error) {
	items, err := s.KV.Query(ctx, pkKept, "")
	if err != nil {
		return 0, err
	}
	revoked := 0
	var first error
	// Each account's grants are read once for the whole sweep, not once per
	// entry: an account with many grants and many kept sign-ins would
	// otherwise spend the sweep's time reading the same list again. A list
	// read at the sweep's start can only be older than the account: revokeNow
	// reads the users afresh before anything is revoked, so a grant made since
	// still keeps its sign-in.
	accounts := map[string][]*Grant{}
	for _, it := range items {
		if ctx.Err() != nil {
			return revoked, cmpErr(first, ctx.Err()) // the rest wait for the next sweep
		}
		tenant, id, ok := strings.Cut(it.SK, "#")
		if ok {
			all, read := accounts[tenant]
			if !read {
				if all, err = s.accountGrants(ctx, tenant); err != nil {
					s.log().WarnContext(ctx, "sweep: a kept sign-in waits for the next sweep", slog.String("grant", id), logerr.Err(err))
					first = cmpErr(first, err)
					continue
				}
				accounts[tenant] = all
			}
			done, did, err := s.settleKept(ctx, tenant, id, all)
			if err != nil {
				s.log().WarnContext(ctx, "sweep: a kept sign-in waits for the next sweep", slog.String("grant", id), logerr.Err(err))
				first = cmpErr(first, err)
				continue
			}
			if !done {
				continue
			}
			if did {
				revoked++
			}
		}
		if _, _, err := s.KV.Delete(ctx, pkKept, it.SK); err != nil {
			first = cmpErr(first, err)
		}
	}
	return revoked, first
}

// settleKept revokes grant id's kept sign-in if no live grant uses it. done
// says the entry can go: the sign-in is revoked, or there is nothing left
// for this entry to do; revoked says this call revoked it. all is the
// account's grants as the sweep read them (accountGrants); a grant this call
// saves is put back into it, so the next entry sees what this one did.
func (s *Server) settleKept(ctx context.Context, tenant, id string, all []*Grant) (done, revoked bool, err error) {
	g, err := s.loadGrant(ctx, tenant, id)
	if errors.Is(err, errNotFound) {
		return true, false, nil
	}
	if err != nil {
		return false, false, err
	}
	// A grant that hasn't ended (its disconnect wasn't saved) uses its own
	// sign-in: its own end handles it.
	if g.Status != StatusDisconnected && g.Status != StatusFailed {
		return true, false, nil
	}
	for _, o := range all {
		if sharesSignIn(g, o) {
			return false, false, nil // still in use: never touched
		}
	}
	// A provider account another ended grant already had revoked is done:
	// asked once.
	if g.Request.Connector != nil && g.Connector != nil {
		if receipt := accountRevoked(g, all); receipt != nil {
			g.Connector.Revocation = receipt
			if err := s.saveGrant(ctx, g); err != nil {
				return false, false, err
			}
			putBack(all, g)
			return true, false, nil
		}
	}
	// revokeUnlessUsed reads the users again, then revokes at the vendor or
	// the provider and drops the token, or errs without dropping a live one.
	// A grant made on the sign-in since the sweep read the account keeps it:
	// nothing was revoked, so nothing is recorded and the entry waits for the
	// next sweep.
	kept, err := s.revokeUnlessUsed(ctx, g)
	if err != nil {
		return false, false, err
	}
	if kept {
		return false, false, nil
	}
	g.event(s.now(), "the sign-in it kept for another connection was revoked: no connection uses it now")
	if err := s.saveGrant(ctx, g); err != nil {
		return false, false, err
	}
	putBack(all, g)
	return true, true, nil
}

// putBack puts g, as just saved, in place of its older copy in all.
func putBack(all []*Grant, g *Grant) {
	for i, o := range all {
		if o.ID == g.ID {
			all[i] = g
			return
		}
	}
}

// accountRevoked is the provider's confirmed revocation of g's connected
// account, if another of the account's grants (all) already has one; nil
// when none does.
func accountRevoked(g *Grant, all []*Grant) *connector.Revocation {
	for _, o := range all {
		if o.ID == g.ID || o.Connector == nil || o.Connector.Revocation == nil {
			continue
		}
		if o.Connector.Revocation.Disabled && sameSignIn(g, o) {
			r := *o.Connector.Revocation
			return &r
		}
	}
	return nil
}
