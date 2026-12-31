package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// kiffRegistration names the relay-owned fields planque registers each tool
// with: its app (K4), the name its people know it by, its vendor's destructive hint, its vendor pins
// (step 3), the operation a broad tool is narrowed to (kiffFixed), and whether
// its arguments are the vendor's own (sendsAsNamed), with the plain settings a managed app's narrowed tool fixes (Settings). A
// grant whose tools were registered before them carries an older stamp, and
// is updated in place (refreshRegistration). At 6 every tool is told once again: what a record at 5 kept of what KIFF took
// counted a tool KIFF refused, and one told nothing at stamp 4, as told (sentKept). At 7 a setting fixed at a yes or no is told
// too, and only the tools that have one are told again. At 8 each value a grant fixes is a pin too, fixed: true (toolPins),
// so KIFF signs it and a held call says it; only the tools that fix one are told again. At 9 a tool whose update KIFF refused
// has its pins told alone, with nothing it refused, so the values it fixes are signed (a refusal took them with it at 8); the
// tools KIFF took at 8 are told nothing again.
var kiffRegistration = "app-pins-fixed-args-9"

// sentKept says a record's Sent and Refused are what KIFF took and what it refused for good: from stamp 6 on. Before it, Sent
// can't say which tools KIFF holds, and a stamp moved tells each tool again.
func sentKept(version string) bool {
	n, err := strconv.Atoi(strings.TrimPrefix(version, "app-pins-fixed-args-"))
	return err == nil && strings.HasPrefix(version, "app-pins-fixed-args-") && n >= 6
}

// pinnedKept says a record at version keeps which tools KIFF took the pins of (registrationRecord.Pinned): every one from
// stamp 9 on.
func pinnedKept(version string) bool {
	n, err := strconv.Atoi(strings.TrimPrefix(version, "app-pins-fixed-args-"))
	return err == nil && strings.HasPrefix(version, "app-pins-fixed-args-") && n >= 9
}

// fixesAValue says pins hold a value the grant fixes (Pin.Fixed), which a call is refused without once KIFF took it.
func fixesAValue(pins []kiff.Pin) bool {
	return slices.ContainsFunc(pins, func(p kiff.Pin) bool { return p.Fixed })
}

// skRegistration keeps, beside a grant, the version its tools were last
// updated with in KIFF. It's its own item, never the grant's record, so the
// update never races a registration that is saving the grant (KIFF probes the
// relay while a grant's tools are registered).
func skRegistration(grant string) string { return "KIFFREG#" + grant + "#" }

type registrationRecord struct {
	Version string `json:"version"`
	At      string `json:"at"`
	// Retry: after a transient failure (KIFF unreachable, a 5xx), no update is tried again before this time, so a
	// slow or down KIFF costs a call at most one try in registrationRetry, never one per call.
	Retry string `json:"retry,omitempty"`
	// Sent is what KIFF took of each tool, by name, as the digest of its update (sentDigest): a stamp moved later
	// tells KIFF only the tools whose update differs, and never every tool of every grant again (sentKept).
	Sent map[string]string `json:"sent,omitempty"`
	// Refused is each tool KIFF refused for good (a 409 or 422), by name, with the digest of what it refused: never asked
	// again at this stamp, and told again at the next.
	Refused map[string]string `json:"refused,omitempty"`
	// Kept says Sent and Refused are what KIFF took and refused, whatever the stamp: every record written from stamp 6 on
	// says it, a try that stopped halfway at an older stamp too.
	Kept bool `json:"kept,omitempty"`
	// Pinned is each tool whose pins KIFF took at this stamp, whole or alone: KIFF signs each of them into the permit of
	// every call, so a fixed value one of them carries unsigned is a real mismatch (pinsTaken), and refused.
	Pinned map[string]bool `json:"pinned,omitempty"`
}

// registrationWrites bounds how many tools this process tells KIFF at once, so a stamp moved never sends every grant's
// tools at the same moment: KIFF's pool is small, and a write it holds past planque's time fails there.
var registrationWrites = make(chan struct{}, 2)

// sentDigest is what an update tells KIFF, as a digest Sent can hold.
func sentDigest(u kiff.Update) string {
	b, _ := json.Marshal(u)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

// registrationRetry is how long a grant waits after a transient failure before its tools are tried again.
const registrationRetry = 15 * time.Minute

// registrationTimeout bounds one refresh, every tool together: it runs beside a call, so a slow KIFF never holds the
// call longer than this, and the call's own cancel never cuts a PATCH in half.
const registrationTimeout = 3 * time.Second

// registrationRecordTimeout bounds the write of a refresh's outcome, which comes after registrationTimeout has run.
const registrationRecordTimeout = 2 * time.Second

// refreshRegistration updates, in KIFF, a connected grant's tools whose
// registration predates kiffRegistration: each tool's app, destructive hint
// and pins, in place (KIFF refuses to register a name already connected, and
// removing it would drop it from under the owner's Cards and held calls).
// The stamp (skRegistration) is set once every tool is updated, gone, or
// refused for good (403, 409, 422: logged once). A transient failure keeps
// the older version and waits registrationRetry before trying again. It never
// stops the call or read it runs in, and holds it at most registrationTimeout. left says the grant still waits to be told:
// a retry not due yet, no slot free, or a failure; the pass of older registrations comes back to it (passRegistrations).
func (s *Server) refreshRegistration(ctx context.Context, g *Grant) (left bool) {
	if g.Status != StatusConnected || g.registering() || len(g.Tools) == 0 || s.KIFF == nil {
		return false
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skRegistration(g.ID), &rec); err == nil {
		if rec.Version == kiffRegistration {
			return false
		}
		if retry, err := time.Parse(time.RFC3339, rec.Retry); err == nil && s.now().Before(retry) {
			return true
		}
	}
	// One of the few slots, or nothing now: the next call or read tries again.
	free, ok := s.registrationSlot(ctx)
	if !ok {
		return true
	}
	defer free()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), registrationTimeout)
	defer cancel()
	// What KIFF is told of a tool rests on its definition, which a list of connections doesn't read.
	if err := s.putBack(ctx, tenantPK(g.Tenant), g); err != nil || !g.whole() {
		s.log().WarnContext(ctx, "registration not updated: a tool's definition couldn't be read", slog.String("grant", g.ID), logerr.Err(err))
		return true
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		s.log().WarnContext(ctx, "registration not updated: no connector key", slog.String("grant", g.ID))
		return true
	}
	// Saved on the grant before KIFF is told, so a call that KIFF sends them back on is taken (takeKIFFFixed). A save that
	// another write beat tells KIFF nothing, and the next call or read tries again.
	if len(g.keepSettings()) > 0 {
		if err := s.saveGrant(ctx, g); err != nil {
			s.log().InfoContext(ctx, "registration not updated: the settings its tools fix weren't kept", slog.String("grant", g.ID), logerr.Err(err))
			return true
		}
	}
	app, name, done := s.appSlug(g), s.signedAppName(g), true
	sent, told, refused, asked := map[string]string{}, map[string]string{}, map[string]string{}, 0
	pinned := map[string]bool{}
	kept := rec.Kept || sentKept(rec.Version)
	for _, t := range toldInOrder(g.Tools) {
		// The operation is the grant's own, as the owner approved it (t.Fixed), never anything a call sent: the
		// refresh runs beside a call, and reads only the stored grant.
		u := kiff.Update{App: app, AppName: name, DestructiveHint: t.DestructiveHint, VendorPins: toolPins(g, t),
			FixedArgs: t.kiffFixedJSON(), VendorArgs: sendsAsNamed(g, t)}
		sent[t.Name] = sentDigest(u)
		// Only what differs from what KIFF took is told, where the record can say it (sentKept): a grant whose tools are as
		// they were is stamped with no call to KIFF, and one KIFF refused before is told again.
		// What KIFF took of the tool's pins is known only from a record that keeps it (pinnedKept): an older one holds a 403 or
		// a 404 in Sent too, with the digest of what KIFF didn't take, so a tool that fixes a value is asked once more there.
		if kept && rec.Sent[t.Name] == sent[t.Name] && (pinnedKept(rec.Version) || !fixesAValue(u.VendorPins)) {
			told[t.Name] = sent[t.Name]
			pinned[t.Name] = rec.Pinned[t.Name]
			continue
		}
		// At most registrationWrites at once, in this process: a write waits here, never in KIFF, and one whose time runs
		// out before its turn isn't sent at all.
		select {
		case registrationWrites <- struct{}{}:
		case <-ctx.Done():
			done = false
			continue
		}
		asked++
		err := s.KIFF.UpdateConnection(ctx, key, t.Name, u)
		<-registrationWrites
		var a *kiff.Answered
		switch {
		case err == nil:
			told[t.Name] = sent[t.Name]
			pinned[t.Name] = len(u.VendorPins) > 0
		case errors.As(err, &a) && a.Status == http.StatusNotFound:
			// The tool isn't connected in KIFF any more: nothing to update.
			told[t.Name] = sent[t.Name]
		case errors.As(err, &a) && a.Status == http.StatusForbidden:
			// KIFF says the tool isn't this relay's to update (an owner's own connection by that name): that won't
			// change, so it's said once and not asked again on every call.
			s.log().WarnContext(ctx, "registration update not ours", slog.String("grant", g.ID), slog.String("tool", t.Name))
			told[t.Name] = sent[t.Name]
		case errors.As(err, &a) && (a.Status == http.StatusConflict || a.Status == http.StatusUnprocessableEntity):
			// KIFF refuses what it always will (never lowering a class, an app already set, a hint going back to
			// false): final for this tool. Said once, in the log a sweep reads, and never asked again on a call.
			s.log().WarnContext(ctx, "registration update refused", slog.String("grant", g.ID), slog.String("tool", t.Name), slog.String("why", a.Msg))
			refused[t.Name] = sent[t.Name]
			// KIFF takes a setting beside those a tool keeps only where its reviewed row names it harmless at that value,
			// and refuses the whole update otherwise. So the rest of it (the app, the vendor's hint) is told again without
			// the yes or no, as KIFF took it before: a fact that changes later still reaches KIFF, and the refusal stands.
			// What KIFF holds now isn't all the vendor gets, since planque still adds the yes or no KIFF refused: never
			// "what a call sends is all", or KIFF would take a call as plain that isn't.
			var tries []kiff.Update
			if fixed, ok := t.kiffFixedJSONWithoutYesOrNo(); ok && a.Status == http.StatusConflict {
				back := u
				back.FixedArgs, back.VendorArgs = fixed, false
				tries = append(tries, back)
			}
			// KIFF takes an update whole or not at all, so one part it must refuse (a fixed value it keeps as it is, an
			// app's name that would lower the tool's class) takes the pins with it, and a value the connection fixes then
			// goes unsigned at every call. Last, the pins alone: with no fixed arguments and no app's name, which KIFF keeps
			// as it has them, so nothing it refused is asked again, and none of its refusals is loosened.
			if len(u.VendorPins) > 0 {
				tries = append(tries, kiff.Update{App: u.App, DestructiveHint: u.DestructiveHint, VendorPins: u.VendorPins})
			}
		again:
			for _, back := range tries {
				select {
				case registrationWrites <- struct{}{}:
				case <-ctx.Done():
					done = false
					break again
				}
				asked++
				err := s.KIFF.UpdateConnection(ctx, key, t.Name, back)
				<-registrationWrites
				switch {
				case err == nil:
					told[t.Name] = sentDigest(back)
					pinned[t.Name] = len(back.VendorPins) > 0
					break again
				case errors.As(err, &a) && (a.Status == http.StatusConflict || a.Status == http.StatusUnprocessableEntity):
					s.log().WarnContext(ctx, "registration update refused in part too", slog.String("grant", g.ID), slog.String("tool", t.Name),
						slog.Bool("pins_alone", back.FixedArgs == nil && back.AppName == ""), slog.String("why", a.Msg))
				default:
					s.log().InfoContext(ctx, "registration not updated yet", slog.String("grant", g.ID), slog.String("tool", t.Name), logerr.Err(err))
					done = false
					break again
				}
			}
		default:
			s.log().InfoContext(ctx, "registration not updated yet", slog.String("grant", g.ID), slog.String("tool", t.Name), logerr.Err(err))
			done = false
		}
	}
	it := store.Item{PK: tenantPK(g.Tenant), SK: skRegistration(g.ID)}
	now := s.now().UTC()
	next := registrationRecord{Version: kiffRegistration, At: now.Format(time.RFC3339), Sent: told, Refused: refused, Kept: true, Pinned: pinned}
	if !done {
		// A transient failure: the older version stays, with each tool KIFF took kept as told, so the next try, after
		// registrationRetry, tells only the rest. What the older record kept is kept only where it can say what KIFF took.
		if kept {
			for name, d := range rec.Sent {
				if _, ok := told[name]; !ok {
					told[name] = d
				}
			}
		}
		next = registrationRecord{Version: rec.Version, At: now.Format(time.RFC3339), Retry: now.Add(registrationRetry).Format(time.RFC3339), Sent: told, Refused: refused, Kept: true}
	}
	s.log().InfoContext(ctx, "registration updated", slog.String("grant", g.ID), slog.Int("tools", len(g.Tools)), slog.Int("asked", asked), slog.Bool("done", done))
	// With a time of its own: a refresh that ran out of its registrationTimeout has none left, and a record never kept would
	// begin it again at the next call or read, with no pause.
	wctx, wcancel := context.WithTimeout(context.WithoutCancel(ctx), registrationRecordTimeout)
	defer wcancel()
	if err := putDoc(wctx, s.KV, it, next, store.Cond{}); err != nil {
		// Updated in KIFF, not stamped here: the next call updates again, to the same values.
		s.log().InfoContext(ctx, "registration updated, not stamped", slog.String("grant", g.ID), logerr.Err(err))
	}
	return !done
}

// registrationSlots is how many registrations are told to KIFF at once, by every copy of planque for every account
// together: KIFF's gateway answers every call it decides on a handful of database connections, and an update of a tool holds
// one while it runs, so planque's updates never take more than two of them, and a person's own call never waits behind
// them. A read of an account's connections, or its apps' reads of each, start many copies at once, and each would tell KIFF
// its own. A refresh takes a slot in the table, a lease for as long as a refresh may take (registrationTimeout and its
// record's time), freed as soon as it ends, and with none free tells KIFF nothing now: the next call, read or pass tries
// again. It takes longer, and nothing waits on it.
const registrationSlots = 2

// pkRegistrationSlots is where the slots are kept: one partition for every account, since the bound is KIFF's.
const pkRegistrationSlots = "KIFFREGSLOTS"

// registrationSlot takes one of the registration slots, and says whether it did, with free, which gives it back once its
// refresh ends: only while it's still the one taken, by a version of its own, so a slot whose lease ran out and that
// another refresh took is never freed under it. A table that can't be read takes none.
func (s *Server) registrationSlot(ctx context.Context) (free func(), ok bool) {
	now := s.now()
	until := now.Add(registrationTimeout + registrationRecordTimeout).UnixMilli()
	mine := rand.Int64N(math.MaxInt64-1) + 1
	for i := range registrationSlots {
		it := store.Item{PK: pkRegistrationSlots, SK: "SLOT#" + strconv.Itoa(i), Doc: []byte("{}"), Lease: until, TTL: now.Add(time.Hour).Unix(), Ver: mine}
		err := s.KV.Put(ctx, it, store.Cond{LeaseFreeAt: now.UnixMilli()})
		if err == nil {
			return func() {
				back := it
				back.Lease, back.Ver = 0, mine+1
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), registrationRecordTimeout)
				defer cancel()
				_ = s.KV.Put(ctx, back, store.Cond{Ver: &mine})
			}, true
		}
		if !errors.Is(err, store.ErrCondition) {
			return nil, false
		}
	}
	return nil, false
}

// keepSettings gives each of g's managed app's narrowed tools that was granted before its settings were kept the ones its grant
// already fixes, as a tool granted today has them (plainSettings): nothing it calls with changes, and KIFF is told what the
// vendor will do (a row added), not the worst it could (cells written over). It answers the tools it changed, by name.
func (g *Grant) keepSettings() map[string]bool {
	changed := map[string]bool{}
	for i := range g.Tools {
		t := &g.Tools[i]
		if t.Connector == nil || !t.narrowed() {
			continue
		}
		// One granted before a yes or no was told keeps what it told, and learns that one too.
		if kept := plainSettings(t.ToolRequest); len(kept) > len(t.Settings) && !slices.ContainsFunc(t.Settings, func(s string) bool { return !slices.Contains(kept, s) }) {
			t.Settings, changed[t.Name] = kept, true
		}
	}
	return changed
}

// toldInOrder is tools in the order KIFF is told them, by what a person's yes rests on: a tool that moves an amount first,
// then any other that isn't a read, then the reads, each kind in the grant's own order. A grant told over several rounds
// (registrationTimeout) has what a held call shows told first.
func toldInOrder(tools []GrantedTool) []GrantedTool {
	kind := func(t GrantedTool) int {
		switch {
		case movesAmount(t.ToolRequest):
			return 0
		case !t.ReadOnly:
			return 1
		}
		return 2
	}
	out := slices.Clone(tools)
	slices.SortStableFunc(out, func(a, b GrantedTool) int { return kind(a) - kind(b) })
	return out
}

// pinsTaken says whether KIFF took this tool's pins at this stamp (registrationRecord.Pinned) before the permit was signed
// (issued), so that it signed each of them into it. A record written in the same second or later goes as not taken: KIFF
// may have been told by this very call, after it signed the permit. false where it can't be read: a fixed value is then
// sent as before, unsigned and logged, and never refused for what planque couldn't read.
func (s *Server) pinsTaken(ctx context.Context, g *Grant, tool string, issued time.Time) bool {
	var rec registrationRecord
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skRegistration(g.ID), &rec); err != nil {
		return false
	}
	at, err := time.Parse(time.RFC3339, rec.At)
	return err == nil && rec.Version == kiffRegistration && rec.Pinned[tool] && at.Before(issued.Truncate(time.Second))
}
