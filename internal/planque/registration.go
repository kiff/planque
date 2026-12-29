package planque

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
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
// is updated in place (refreshRegistration).
const kiffRegistration = "app-pins-fixed-args-5"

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
// stops the call or read it runs in, and holds it at most registrationTimeout.
func (s *Server) refreshRegistration(ctx context.Context, g *Grant) {
	if g.Status != StatusConnected || g.registering() || len(g.Tools) == 0 || s.KIFF == nil {
		return
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skRegistration(g.ID), &rec); err == nil {
		if rec.Version == kiffRegistration {
			return
		}
		if retry, err := time.Parse(time.RFC3339, rec.Retry); err == nil && s.now().Before(retry) {
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), registrationTimeout)
	defer cancel()
	// What KIFF is told of a tool rests on its definition, which a list of connections doesn't read.
	if err := s.putBack(ctx, tenantPK(g.Tenant), g); err != nil || !g.whole() {
		s.log().WarnContext(ctx, "registration not updated: a tool's definition couldn't be read", slog.String("grant", g.ID), logerr.Err(err))
		return
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		s.log().WarnContext(ctx, "registration not updated: no connector key", slog.String("grant", g.ID))
		return
	}
	// Saved on the grant before KIFF is told, so a call that KIFF sends them back on is taken (takeKIFFFixed). A save that
	// another write beat tells KIFF nothing, and the next call or read tries again.
	if g.keepSettings() {
		if err := s.saveGrant(ctx, g); err != nil {
			s.log().InfoContext(ctx, "registration not updated: the settings its tools fix weren't kept", slog.String("grant", g.ID), logerr.Err(err))
			return
		}
	}
	app, name, done := s.appSlug(g), s.signedAppName(g), true
	for _, t := range g.Tools {
		// The operation is the grant's own, as the owner approved it (t.Fixed), never anything a call sent: the
		// refresh runs beside a call, and reads only the stored grant.
		err := s.KIFF.UpdateConnection(ctx, key, t.Name, kiff.Update{App: app, AppName: name, DestructiveHint: t.DestructiveHint, VendorPins: toolPins(g, t),
			FixedArgs: t.kiffFixedJSON(), VendorArgs: sendsAsNamed(g, t)})
		var a *kiff.Answered
		switch {
		case err == nil:
		case errors.As(err, &a) && a.Status == http.StatusNotFound:
			// The tool isn't connected in KIFF any more: nothing to update.
		case errors.As(err, &a) && a.Status == http.StatusForbidden:
			// KIFF says the tool isn't this relay's to update (an owner's own connection by that name): that won't
			// change, so it's said once and not asked again on every call.
			s.log().WarnContext(ctx, "registration update not ours", slog.String("grant", g.ID), slog.String("tool", t.Name))
		case errors.As(err, &a) && (a.Status == http.StatusConflict || a.Status == http.StatusUnprocessableEntity):
			// KIFF refuses what it always will (never lowering a class, an app already set, a hint going back to
			// false): final for this tool. Said once, in the log a sweep reads, and never asked again on a call.
			s.log().WarnContext(ctx, "registration update refused", slog.String("grant", g.ID), slog.String("tool", t.Name), slog.String("why", a.Msg))
		default:
			s.log().InfoContext(ctx, "registration not updated yet", slog.String("grant", g.ID), slog.String("tool", t.Name), logerr.Err(err))
			done = false
		}
	}
	it := store.Item{PK: tenantPK(g.Tenant), SK: skRegistration(g.ID)}
	now := s.now().UTC()
	next := registrationRecord{Version: kiffRegistration, At: now.Format(time.RFC3339)}
	if !done {
		// A transient failure: the older version stays, and the next try waits registrationRetry.
		next = registrationRecord{Version: rec.Version, At: now.Format(time.RFC3339), Retry: now.Add(registrationRetry).Format(time.RFC3339)}
	}
	// With a time of its own: a refresh that ran out of its registrationTimeout has none left, and a record never kept would
	// begin it again at the next call or read, with no pause.
	wctx, wcancel := context.WithTimeout(context.WithoutCancel(ctx), registrationRecordTimeout)
	defer wcancel()
	if err := putDoc(wctx, s.KV, it, next, store.Cond{}); err != nil {
		// Updated in KIFF, not stamped here: the next call updates again, to the same values.
		s.log().InfoContext(ctx, "registration updated, not stamped", slog.String("grant", g.ID), logerr.Err(err))
	}
}

// refreshAllAtOnce bounds how many grants one read refreshes at the same time.
const refreshAllAtOnce = 8

// refreshAll runs refreshRegistration for each of gs together, at most
// refreshAllAtOnce at a time, and returns when all are done. Each is bounded
// by registrationTimeout, so a read waits about that long for up to
// refreshAllAtOnce older grants (and that again for each such number past
// it, once ever per grant); a grant already stamped costs one read of its
// stamp.
func (s *Server) refreshAll(ctx context.Context, gs []*Grant) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, refreshAllAtOnce)
	for _, g := range gs {
		wg.Add(1)
		slots <- struct{}{}
		go func(g *Grant) {
			defer func() { <-slots; wg.Done() }()
			s.refreshRegistration(ctx, g)
		}(g)
	}
	wg.Wait()
}

// keepSettings gives each of g's managed app's narrowed tools that was granted before its settings were kept the ones its grant
// already fixes, as a tool granted today has them (plainSettings): nothing it calls with changes, and KIFF is told what the
// vendor will do (a row added), not the worst it could (cells written over). It says whether any tool changed.
func (g *Grant) keepSettings() bool {
	changed := false
	for i := range g.Tools {
		t := &g.Tools[i]
		if t.Connector == nil || !t.narrowed() || len(t.Settings) > 0 {
			continue
		}
		if kept := plainSettings(t.ToolRequest); len(kept) > 0 {
			t.Settings, changed = kept, true
		}
	}
	return changed
}
