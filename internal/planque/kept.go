package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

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

// keptFor is why a sign-in is kept: the living connection that uses it, so that the sweep asks after that one alone, and since
// when (unix seconds). For is empty where it isn't known: an entry from before it was written, or a list that couldn't be read.
type keptFor struct {
	For   string `json:"for,omitempty"`
	Since int64  `json:"since,omitempty"`
}

// markKept indexes g, which ended keeping its sign-in for another grant, user
// ("" when they couldn't be read). The entry is harmless if g's own save then
// fails: the sweep acts only on a grant that has ended.
func (s *Server) markKept(ctx context.Context, g *Grant, user string) error {
	k := keptFor{}
	if _, err := getDoc(ctx, s.KV, pkKept, keptSK(g.Tenant, g.ID), &k); err != nil && !errors.Is(err, errNotFound) {
		return fmt.Errorf("read the sign-in kept for another connection: %w", err)
	}
	k.For = user
	if k.Since == 0 {
		k.Since = s.now().Unix()
	}
	if err := putDoc(ctx, s.KV, store.Item{PK: pkKept, SK: keptSK(g.Tenant, g.ID)}, k, store.Cond{}); err != nil {
		return fmt.Errorf("index the sign-in kept for another connection: %w", err)
	}
	return nil
}

// keptEach is how long one kept sign-in may take, so that a vendor that never answers holds none of the others.
const keptEach = 4 * time.Second

// sweepKeptAt is the entry a pass that ran out of time stopped at: the next one begins after it.
var sweepKeptAt = store.Item{PK: "ONCE", SK: "sweep-kept-at"}

type keptAt struct {
	After string `json:"after"`
}

// The ways a pass leaves a kept sign-in.
type keptNow int

const (
	keptInUse     keptNow = iota // a living connection uses it: never touched
	keptGivenBack                // revoked by this call
	keptSettled                  // nothing was left to do for it
	keptRefused                  // its vendor or provider didn't confirm
	keptUnread                   // planque's own records couldn't be read or written
)

// SweepKept revokes each kept sign-in no live grant uses any more, at the
// vendor or the connection provider, then drops it. A sign-in a live grant
// uses is never touched, and its entry waits for the next sweep.
//
// Whether one is still used is a question about one connection: the one it's kept for, read by its id. Only when that one has
// ended are the account's living connections read, once for the pass, for another that uses it. The ones kept longest come
// first. A pass that runs out of time has given back what it reached, and the next begins after where it stopped.
//
// It returns how many sign-ins it revoked, and the first error; a failure keeps the entry for the next sweep. What's left is
// logged as a number ("waiting"), which an alarm reads (deploy/aws.sh).
func (s *Server) SweepKept(ctx context.Context) (int, error) {
	items, err := s.KV.Query(ctx, pkKept, "")
	if err != nil {
		return 0, err
	}
	var at keptAt
	if _, err := getDoc(ctx, s.KV, sweepKeptAt.PK, sweepKeptAt.SK, &at); err != nil && !errors.Is(err, errNotFound) {
		s.log().WarnContext(ctx, "sweep: where the last pass over kept sign-ins stopped isn't known", logerr.Err(err))
	}
	entries := keptInOrder(items, at.After)
	var first error
	n, refused := map[keptNow]int{}, map[string]int{}
	living := map[string][]*Grant{}
	reached, last := 0, ""
	for _, e := range entries {
		if ctx.Err() != nil {
			first = cmpErr(first, ctx.Err())
			break
		}
		last = e.sk
		each, cancel := context.WithTimeout(ctx, keptEach)
		now, vendor, err := s.settleKept(each, e, living)
		cancel()
		if err != nil {
			first = cmpErr(first, err)
			if ctx.Err() != nil {
				break // cut by the pass's own time: not reached, and no vendor's refusal
			}
			s.log().WarnContext(ctx, "sweep: a kept sign-in waits for the next sweep", slog.String("grant", e.id), logerr.Err(err))
		}
		reached++
		n[now]++
		if now == keptRefused {
			refused[vendor]++
		}
	}
	left := len(entries) - reached
	// Past the pass's own time, so the note has a moment of its own.
	note, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if left > 0 {
		if err := putDoc(note, s.KV, sweepKeptAt, keptAt{After: last}, store.Cond{}); err != nil {
			s.log().WarnContext(ctx, "sweep: where this pass stopped isn't kept", logerr.Err(err))
		}
	} else if at.After != "" {
		_, _, _ = s.KV.Delete(note, sweepKeptAt.PK, sweepKeptAt.SK)
	}
	s.log().InfoContext(ctx, "sweep: kept sign-ins", slog.Int("given_back", n[keptGivenBack]), slog.Int("in_use", n[keptInUse]),
		slog.Int("waiting", left+n[keptRefused]+n[keptUnread]), slog.Int("not_reached", left), slog.Int("unread", n[keptUnread]), slog.Any("refused", refused))
	return n[keptGivenBack], first
}

// keptEntry is one entry of the index.
type keptEntry struct {
	keptFor
	sk, tenant, id string
}

// keptInOrder are the entries, the ones kept longest first, begun after the one named after when it's among them.
func keptInOrder(items []store.Item, after string) []keptEntry {
	out := make([]keptEntry, 0, len(items))
	for _, it := range items {
		e := keptEntry{sk: it.SK}
		e.tenant, e.id, _ = strings.Cut(it.SK, "#")
		_ = json.Unmarshal(it.Doc, &e.keptFor) // unread, it's looked at as one that says nothing
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b keptEntry) int { return cmp.Or(cmp.Compare(a.Since, b.Since), strings.Compare(a.sk, b.sk)) })
	if i := slices.IndexFunc(out, func(e keptEntry) bool { return e.sk == after }); i >= 0 {
		out = slices.Concat(out[i+1:], out[:i+1])
	}
	return out
}

// settleKept revokes e's kept sign-in if no live grant uses it, and drops the entry once there's nothing left for it to do. living
// are the accounts' living connections as this pass read them. vendor is who it was asked of, when it refused.
func (s *Server) settleKept(ctx context.Context, e keptEntry, living map[string][]*Grant) (now keptNow, vendor string, err error) {
	drop := func(now keptNow) (keptNow, string, error) {
		if _, _, err := s.KV.Delete(ctx, pkKept, e.sk); err != nil {
			return keptUnread, "", err
		}
		return now, "", nil
	}
	g, err := s.loadRecord(ctx, e.tenant, e.id)
	if errors.Is(err, errNotFound) {
		return drop(keptSettled)
	}
	if err != nil {
		return keptUnread, "", err
	}
	// A grant that hasn't ended (its disconnect wasn't saved) uses its own
	// sign-in: its own end handles it.
	if g.live() {
		return drop(keptSettled)
	}
	if e.For != "" {
		o, err := s.loadRecord(ctx, e.tenant, e.For)
		if err != nil && !errors.Is(err, errNotFound) {
			return keptUnread, "", err
		}
		if err == nil && usesSignIn(g, o) {
			return keptInUse, "", nil
		}
	}
	// The one it was kept for has ended: another may use it. A list read
	// earlier in the pass can only be older than the account: it says that one
	// is used, and never that none is.
	all, read := living[e.tenant]
	if !read {
		if all, err = s.livingGrants(ctx, e.tenant); err != nil {
			return keptUnread, "", fmt.Errorf("%w: %w", errUsersUnread, err)
		}
		living[e.tenant] = all
	}
	if i := slices.IndexFunc(all, func(o *Grant) bool { return usesSignIn(g, o) }); i >= 0 {
		if err := s.markKept(ctx, g, all[i].ID); err != nil {
			return keptUnread, "", err
		}
		return keptInUse, "", nil
	}
	// revokeUnlessUsed reads the users again, then revokes at the vendor or
	// the provider and drops the token, or errs without dropping a live one.
	// A grant made on the sign-in since the pass read the account keeps it:
	// nothing was revoked, so nothing is recorded and the entry waits for the
	// next sweep.
	kept, err := s.revokeUnlessUsed(ctx, g)
	if errors.Is(err, errUsersUnread) {
		return keptUnread, "", err
	}
	if err != nil {
		return keptRefused, vendorOf(g), err
	}
	if kept {
		return keptInUse, "", nil
	}
	done, what := keptGivenBack, "the sign-in it kept for another connection was revoked: no connection uses it now"
	if c := g.Connector; c != nil && c.Revocation != nil && c.Revocation.Gone {
		done, what = keptSettled, "the sign-in it kept for another connection is gone at its provider already"
	}
	g.event(s.now(), what)
	if err := s.saveGrant(ctx, g); err != nil {
		return keptUnread, "", err
	}
	return drop(done)
}

// vendorOf is who a grant's sign-in is given back to, for a count: the app at a connection provider, or the vendor's host.
func vendorOf(g *Grant) string {
	if c := g.Request.Connector; c != nil {
		return c.Provider + ":" + c.Toolkit
	}
	return hostOf(cmp.Or(g.Vendor.Issuer, g.Request.Server))
}
