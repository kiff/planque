package planque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/store"
)

// A grant registered before KIFF read its tools' app, hint and pins is updated in KIFF in place, once: every tool,
// then the grant is stamped, and the next call or read sends nothing. Registering again is never tried, since KIFF
// refuses a name already connected and removing it would drop it from under the owner's Cards.
func TestAnOlderRegistrationIsUpdatedInPlaceOnce(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	e.s.refreshRegistration(ctx, g)
	if e.kiff.Patched != len(g.Tools) {
		t.Fatalf("updated %d tools, want %d", e.kiff.Patched, len(g.Tools))
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration {
		t.Fatalf("not stamped: %+v %v", rec, err)
	}
	now, _ := e.s.loadGrant(ctx, tenant, g.ID)
	if now.ver != g.ver {
		t.Fatalf("the grant's own record was written: version %d, was %d", now.ver, g.ver)
	}
	e.s.refreshRegistration(ctx, now)
	if e.kiff.Patched != len(g.Tools) {
		t.Fatalf("updated again: %d", e.kiff.Patched)
	}
	if got := len(e.kiff.Connections(tenant)); got != len(g.Tools) {
		t.Fatalf("connections %d after the update, want %d: nothing removed or added", got, len(g.Tools))
	}
}

// KIFF refusing an update for good (it never lowers a tool's class) is final for the tool: one PATCH, stamped, and no
// later call sends another.
func TestARefusedUpdateIsSentOnce(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.kiff.RefusePatch = 409
	for range 3 {
		e.s.refreshRegistration(context.Background(), g)
	}
	if e.kiff.PatchTries != len(g.Tools) {
		t.Fatalf("%d PATCHes for %d tools over three calls, want one each", e.kiff.PatchTries, len(g.Tools))
	}
	var rec registrationRecord
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration {
		t.Fatalf("not stamped after a final refusal: %+v, %v", rec, err)
	}
}

// A transient failure (KIFF down) leaves the older version and waits registrationRetry: calls within it send
// nothing, and the first after it tries again.
func TestATransientFailureWaitsBeforeTryingAgain(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.kiff.RefusePatch = 503
	e.s.refreshRegistration(context.Background(), g)
	e.s.refreshRegistration(context.Background(), g)
	if e.kiff.PatchTries != len(g.Tools) {
		t.Fatalf("%d PATCHes within the wait, want %d", e.kiff.PatchTries, len(g.Tools))
	}
	e.kiff.RefusePatch = 0
	later := time.Now().Add(registrationRetry + time.Minute)
	e.s.Now = func() time.Time { return later }
	e.s.refreshRegistration(context.Background(), g)
	var rec registrationRecord
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration || e.kiff.Patched != len(g.Tools) {
		t.Fatalf("after the wait: %+v, %v, %d updated", rec, err, e.kiff.Patched)
	}
}

// A tool KIFF says isn't the relay's to update (403) is said once: the grant is stamped, so no call asks again.
func TestAnUpdateThatIsntOursIsNotAskedAgain(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	e.kiff.RefusePatch = 403
	e.s.refreshRegistration(context.Background(), g)
	var rec registrationRecord
	if _, err := getDoc(context.Background(), e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration {
		t.Fatalf("not stamped after 403: %+v, %v", rec, err)
	}
}

// A narrowed read registered before planque sent KIFF its operation gets it in place, from the grant's own approved
// pin, never from a call: the refresh reads only the stored grant. A tool with no narrowed operation sends none, and
// a tool KIFF already holds at another operation is refused for good, never sent another value.
func TestAnOlderNarrowedReadGetsItsApprovedOperationInPlace(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	read := stripeReadPinned(stripeListInvoices)
	g.Tools = append(g.Tools, read)
	// As KIFF holds it, registered before the operation was sent.
	e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: read.Name, Tool: read.Name, URL: g.Audience}})
	// Its grant was stamped by the update that sent app, hint and pins only: that stamp is older now.
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.s.refreshRegistration(ctx, g)
	c, _ := e.kiff.Connection(tenant, read.Name)
	if string(c.FixedArgs) != `{"stripe_api_operation_id":"GetInvoices"}` {
		t.Fatalf("KIFF holds %s, want the grant's own operation", c.FixedArgs)
	}
	for _, other := range g.Tools[:len(g.Tools)-1] {
		if c, _ := e.kiff.Connection(tenant, other.Name); c.FixedArgs != nil {
			t.Fatalf("%s: fixed arguments %s sent for a tool with no narrowed operation", other.Name, c.FixedArgs)
		}
	}

	// KIFF already holds another operation for it: refused (409), stamped, and not sent again.
	e2 := newEnv(t)
	g2 := e2.connect()
	payouts := stripeReadPinned(stripeListPayouts)
	g2.Tools = append(g2.Tools, payouts)
	e2.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: payouts.Name, Tool: payouts.Name, URL: g2.Audience,
		FixedArgs: json.RawMessage(`{"stripe_api_operation_id":"GetInvoices"}`)}})
	e2.s.refreshRegistration(ctx, g2)
	tries := e2.kiff.PatchTries
	if c, _ := e2.kiff.Connection(tenant, payouts.Name); string(c.FixedArgs) != `{"stripe_api_operation_id":"GetInvoices"}` {
		t.Fatalf("KIFF's operation changed: %s", c.FixedArgs)
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, e2.s.KV, tenantPK(tenant), skRegistration(g2.ID), &rec); err != nil || rec.Version != kiffRegistration {
		t.Fatalf("a refusal for good isn't stamped: %+v %v", rec, err)
	}
	e2.s.refreshRegistration(ctx, g2)
	if e2.kiff.PatchTries != tries {
		t.Fatalf("asked again: %d PATCHes, was %d", e2.kiff.PatchTries, tries)
	}
}

// An older narrowed read is refused by KIFF until its operation is held, and
// a relayed call was the only way in: so reading the grant refreshes it too,
// with no call. Only a reader of the grant triggers it, it sends the grant's
// own operation as the owner approved it, and once stamped it isn't sent again.
//
// Fails when getGrant doesn't refresh, or refreshes for a caller it refuses.
func TestReadingAnOlderNarrowedReadsGrantGivesKIFFItsOperation(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	read := stripeReadPinned(stripeListInvoices)
	g.Tools = append(g.Tools, read)
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: read.Name, Tool: read.Name, URL: g.Audience}})
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	path := "/v1/accounts/" + tenant + "/grants/" + g.ID

	// A caller the read refuses refreshes nothing.
	if st, _ := e.do("GET", path, nil, nil, "k_nobody"); st == http.StatusOK {
		t.Fatal("an unknown key read the grant")
	}
	if c, _ := e.kiff.Connection(tenant, read.Name); c.FixedArgs != nil || e.kiff.PatchTries != 0 {
		t.Fatalf("refreshed for a refused read: %s, %d PATCHes", c.FixedArgs, e.kiff.PatchTries)
	}

	if st, _ := e.do("GET", path, nil, nil, "k_setup"); st != http.StatusOK {
		t.Fatalf("read: %d", st)
	}
	if c, _ := e.kiff.Connection(tenant, read.Name); string(c.FixedArgs) != `{"stripe_api_operation_id":"GetInvoices"}` {
		t.Fatalf("KIFF holds %s after the grant was read, want the grant's own operation", c.FixedArgs)
	}
	tries := e.kiff.PatchTries
	if st, _ := e.do("GET", path, nil, nil, "k_setup"); st != http.StatusOK || e.kiff.PatchTries != tries {
		t.Fatalf("read again: %d, %d PATCHes, was %d", st, e.kiff.PatchTries, tries)
	}
}

// The account's connections list, which an app reads before a card it shows, only reads: an older grant is told to KIFF
// by planque's own pass, with no call, no read of the grant and no list, so one whose calls KIFF holds is told too. A pass
// after a whole round reads nothing more for that version.
//
// Fails when the list tells KIFF, or when the pass doesn't.
func TestAnOlderGrantIsToldByThePassAndNeverByTheList(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	read := stripeReadPinned(stripeListInvoices)
	g.Tools = append(g.Tools, read)
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: read.Name, Tool: read.Name, URL: g.Audience}})
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	tries := e.kiff.PatchTries
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, "k_setup"); st != http.StatusOK || e.kiff.PatchTries != tries {
		t.Fatalf("the list: %d, %d PATCHes, was %d", st, e.kiff.PatchTries, tries)
	}
	e.s.passRegistrations(ctx)
	if c, _ := e.kiff.Connection(tenant, read.Name); string(c.FixedArgs) != `{"stripe_api_operation_id":"GetInvoices"}` {
		t.Fatalf("KIFF holds %s after the pass, want the grant's own operation", c.FixedArgs)
	}
	var at registrationPass
	if _, err := getDoc(ctx, e.s.KV, registrationPassItem.PK, registrationPassItem.SK, &at); err != nil || !at.Done || at.Version != kiffRegistration {
		t.Fatalf("the pass's place after a whole round: %+v %v", at, err)
	}
	tries = e.kiff.PatchTries
	e.s.passRegistrations(ctx)
	if e.kiff.PatchTries != tries {
		t.Fatalf("a pass after its round sent %d PATCHes", e.kiff.PatchTries-tries)
	}
}

// A grant KIFF won't take now holds up no other: the pass tries every older grant in one run, and goes round the table
// again until a whole round leaves none.
//
// Fails when the pass stops at the first grant it can't tell, or calls a round done with one left.
func TestThePassGoesPastAGrantItCantTellAndRoundAgain(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	at := time.Now()
	e.s.Now = func() time.Time { return at }
	var ids []string
	for i := range 3 {
		c := siblingOfGrant(t, e, g, fmt.Sprintf("grt_older_%02d", i))
		if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(c.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.ID)
	}
	e.kiff.RefusePatch = http.StatusServiceUnavailable
	tries := e.kiff.PatchTries
	e.s.passRegistrations(ctx)
	if got := e.kiff.PatchTries - tries; got < len(ids) {
		t.Fatalf("with KIFF failing, one run tried %d PATCHes for %d older grants: it stopped at one", got, len(ids))
	}
	var place registrationPass
	if _, err := getDoc(ctx, e.s.KV, registrationPassItem.PK, registrationPassItem.SK, &place); err != nil || place.Done {
		t.Fatalf("a round with grants left: %+v %v", place, err)
	}
	// KIFF answers again, and their retry is due: the next round tells each, and is done.
	e.kiff.RefusePatch = 0
	at = at.Add(registrationRetry + time.Minute)
	e.s.passRegistrations(ctx)
	e.s.passRegistrations(ctx)
	for _, id := range ids {
		var rec registrationRecord
		if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(id), &rec); err != nil || rec.Version != kiffRegistration {
			t.Fatalf("%s not told: %+v %v", id, rec, err)
		}
	}
	if _, err := getDoc(ctx, e.s.KV, registrationPassItem.PK, registrationPassItem.SK, &place); err != nil || !place.Done {
		t.Fatalf("the pass after every grant was told: %+v %v", place, err)
	}
}

// Only a connected grant is refreshed. Reading a grant that's still being
// signed, that failed, or that's being ended or is disconnected sends KIFF
// nothing, even when its registration predates the current one: its tools
// aren't KIFF's to hold, or are on their way out. Since a grant read and the
// connections list now refresh, this is what stands between a read and a
// PATCH for a grant that isn't connected.
//
// Fails when refreshRegistration stops checking the grant's status.
func TestReadingAGrantThatIsNotConnectedSendsKIFFNothing(t *testing.T) {
	for _, status := range []string{StatusApproved, StatusFailed, StatusEnding, StatusDisconnected} {
		t.Run(status, func(t *testing.T) {
			e := newEnv(t)
			g := e.connect()
			ctx := context.Background()
			read := stripeReadPinned(stripeListInvoices)
			g.Tools = append(g.Tools, read)
			g.Status = status
			if err := e.s.saveGrant(ctx, g); err != nil {
				t.Fatal(err)
			}
			e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: read.Name, Tool: read.Name, URL: g.Audience}})
			if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
				t.Fatal(err)
			}
			e.do("GET", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, nil, "k_setup")
			if c, _ := e.kiff.Connection(tenant, read.Name); c.FixedArgs != nil || e.kiff.PatchTries != 0 {
				t.Fatalf("a %s grant's read sent KIFF %s, %d PATCHes", status, c.FixedArgs, e.kiff.PatchTries)
			}
		})
	}
}

// A managed app's narrowed tool granted before its settings were kept (a sheet's row added, which KIFF held as a delete) gets
// them at its grant's next refresh, once: kept on the grant before KIFF is told, so the relay takes KIFF's call that carries them
// back, and KIFF is told each at the value the grant pins. Nothing it calls with changes.
//
// Fails when the refresh tells KIFF nothing new for it, tells KIFF before the grant keeps them, or asks again once stamped.
func TestAnOlderManagedToolIsToldTheSettingsItFixesInPlace(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	g.Request.Connector = &ConnectorRequest{Provider: "composio", Toolkit: "googlesheets"}
	req := ToolRequest{Tool: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND", Name: "add_row",
		Arguments: map[string]Argument{"spreadsheet_id": {Path: "spreadsheet_id", Type: "string"}, "values": {Path: "values", Type: "array"}},
		Fixed:     map[string]json.RawMessage{"insertDataOption": json.RawMessage(`"INSERT_ROWS"`), "range.sheet": json.RawMessage(`"Quotes"`)}}
	add := GrantedTool{ToolRequest: req, InputSchema: req.schema(), Connector: &connector.Tool{Slug: req.Tool, Toolkit: "googlesheets"}}
	g.Tools = append(g.Tools, add)
	e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: add.Name, Tool: add.Name, URL: g.Audience}})
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-fixed-args-4"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.s.refreshRegistration(ctx, g)
	c, _ := e.kiff.Connection(tenant, add.Name)
	if string(c.FixedArgs) != `{"insertDataOption":"INSERT_ROWS"}` {
		t.Fatalf("KIFF holds %s, want the setting the grant fixes, and not the one inside another argument", c.FixedArgs)
	}
	stored, err := e.s.loadGrant(ctx, tenant, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var kept *GrantedTool
	for i := range stored.Tools {
		if stored.Tools[i].Name == add.Name {
			kept = &stored.Tools[i]
		}
	}
	if kept == nil || len(kept.Settings) != 1 || kept.Settings[0] != "insertDataOption" {
		t.Fatalf("the grant keeps %+v", kept)
	}
	args := map[string]any{"insertDataOption": "INSERT_ROWS", "values": []any{}}
	if err := kept.takeKIFFFixed(args); err != nil || args["insertDataOption"] != nil {
		t.Fatalf("KIFF's call with the setting back: %v, %v", err, args)
	}
	for _, other := range stored.Tools {
		if other.Name != add.Name && len(other.Settings) > 0 {
			t.Fatalf("%s: settings %v for a tool that isn't a managed app's", other.Name, other.Settings)
		}
	}
	tries := e.kiff.PatchTries
	e.s.refreshRegistration(ctx, stored)
	if e.kiff.PatchTries != tries {
		t.Fatalf("asked again: %d PATCHes, was %d", e.kiff.PatchTries, tries)
	}
}

// spentWritesRefused is a store that refuses a write whose time is over, as the table's client does.
type spentWritesRefused struct{ store.KV }

func (k spentWritesRefused) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return k.KV.Put(ctx, it, c)
}

// A refresh that runs out of its time keeps its outcome all the same: the older stamp, and the pause before the next try. So
// the next call or read asks KIFF nothing within that pause, and a KIFF slower than planque's time is never asked again and
// again, each call of each connection.
//
// Fails when the record is written with the refresh's own spent time.
func TestARefreshThatRanOutOfTimeKeepsItsPause(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	e.s.KV = spentWritesRefused{e.s.KV}
	e.kiff.PatchSlow = registrationTimeout + 500*time.Millisecond
	e.s.refreshRegistration(ctx, g)
	var rec registrationRecord
	if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Retry == "" || rec.Version == kiffRegistration {
		t.Fatalf("after a refresh that ran out of time: %+v, %v", rec, err)
	}
	tries := e.kiff.PatchTries
	e.s.refreshRegistration(ctx, g)
	if e.kiff.PatchTries != tries {
		t.Fatalf("asked again within the pause: %d PATCHes, was %d", e.kiff.PatchTries, tries)
	}
}

// A stamp moved tells KIFF only what differs from what it took: a grant whose tools are as they were is stamped with no call, a
// try that KIFF took halfway goes on with the rest, and a tool KIFF refused for good is told again at the next stamp alone.
// From a record before stamp 6, which can't say what KIFF took, every tool is told once.
//
// Fails when a stamp moved tells KIFF every tool of every grant, a try that stopped halfway begins again from the start, or a
// tool KIFF refused is never told again.
func TestAStampMovedTellsKIFFOnlyWhatChanged(t *testing.T) {
	ctx := context.Background()
	was := kiffRegistration
	t.Cleanup(func() { kiffRegistration = was })
	stampAt := func(e *env, g *Grant, v string) {
		t.Helper()
		if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: v}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	record := func(e *env, g *Grant) registrationRecord {
		t.Helper()
		var rec registrationRecord
		if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	// leased moves the clock past the account's registration slots (registrationSlot).
	leased := func(e *env, by time.Duration) {
		at := time.Now().Add(by)
		e.s.Now = func() time.Time { return at }
	}
	sheets := func(e *env, g *Grant, names ...string) {
		g.Request.Connector = &ConnectorRequest{Provider: "composio", Toolkit: "googlesheets"}
		for _, name := range names {
			req := ToolRequest{Tool: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND", Name: name,
				Arguments: map[string]Argument{"values": {Path: "values", Type: "array"}},
				Fixed:     map[string]json.RawMessage{"insertDataOption": json.RawMessage(`"INSERT_ROWS"`)}}
			g.Tools = append(g.Tools, GrantedTool{ToolRequest: req, InputSchema: req.schema(), Connector: &connector.Tool{Slug: req.Tool, Toolkit: "googlesheets"}})
			e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: name, Tool: name, URL: g.Audience}})
		}
	}

	// From stamp 5, whose sent can't say what KIFF took though it names every tool, every tool once; at the next stamp,
	// nothing new and KIFF isn't asked.
	e := newEnv(t)
	g := e.connect()
	stampAt(e, g, "app-pins-1")
	e.s.refreshRegistration(ctx, g)
	full := record(e, g).Sent
	if len(full) != len(g.Tools) {
		t.Fatalf("a first refresh kept %d of %d tools", len(full), len(g.Tools))
	}
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-fixed-args-5", Sent: full}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	leased(e, time.Minute)
	tries := e.kiff.PatchTries
	e.s.refreshRegistration(ctx, g)
	if rec := record(e, g); rec.Version != kiffRegistration || !rec.Kept || e.kiff.PatchTries-tries != len(g.Tools) {
		t.Fatalf("from stamp 5: %+v, %d PATCHes for %d tools", rec, e.kiff.PatchTries-tries, len(g.Tools))
	}
	kiffRegistration = "app-pins-fixed-args-7"
	leased(e, 2*time.Minute)
	tries = e.kiff.PatchTries
	e.s.refreshRegistration(ctx, g)
	if rec := record(e, g); rec.Version != kiffRegistration || e.kiff.PatchTries != tries {
		t.Fatalf("a grant with nothing new: %+v, asked KIFF %d times", rec, e.kiff.PatchTries-tries)
	}

	// Two tools, KIFF refusing one for now: the other is taken and remembered, and the next try tells only the one refused.
	kiffRegistration = "app-pins-fixed-args-6"
	e2 := newEnv(t)
	g2 := e2.connect()
	g2.Tools = nil
	sheets(e2, g2, "add_row", "add_line")
	stampAt(e2, g2, "app-pins-fixed-args-5")
	e2.kiff.RefuseTool = map[string]int{"add_line": 503}
	e2.s.refreshRegistration(ctx, g2)
	if c, _ := e2.kiff.Connection(tenant, "add_row"); c.FixedArgs == nil || e2.kiff.PatchTries != 2 {
		t.Fatalf("the tool KIFF takes isn't told, or not both asked: %d PATCHes", e2.kiff.PatchTries)
	}
	tries = e2.kiff.PatchTries
	e2.kiff.RefuseTool = nil
	leased(e2, registrationRetry+time.Minute)
	stored, _ := e2.s.loadGrant(ctx, tenant, g2.ID)
	e2.s.refreshRegistration(ctx, stored)
	if c, _ := e2.kiff.Connection(tenant, "add_line"); c.FixedArgs == nil || e2.kiff.PatchTries != tries+1 {
		t.Fatalf("the next try asked KIFF %d times, want the one it refused alone", e2.kiff.PatchTries-tries)
	}
	if rec := record(e2, g2); rec.Version != kiffRegistration {
		t.Fatalf("after the next try: %+v", rec)
	}

	// KIFF refusing one for good: stamped, kept apart, and told again at the next stamp alone.
	e3 := newEnv(t)
	g3 := e3.connect()
	g3.Tools = nil
	sheets(e3, g3, "add_row", "add_line")
	stampAt(e3, g3, "app-pins-fixed-args-5")
	e3.kiff.RefuseTool = map[string]int{"add_line": 409}
	e3.s.refreshRegistration(ctx, g3)
	rec := record(e3, g3)
	if rec.Version != kiffRegistration || rec.Refused["add_line"] == "" || rec.Sent["add_line"] != "" || rec.Sent["add_row"] == "" {
		t.Fatalf("a refusal for good: %+v", rec)
	}
	e3.kiff.RefuseTool = nil
	kiffRegistration = "app-pins-fixed-args-7"
	leased(e3, time.Minute)
	tries = e3.kiff.PatchTries
	stored, _ = e3.s.loadGrant(ctx, tenant, g3.ID)
	e3.s.refreshRegistration(ctx, stored)
	if c, _ := e3.kiff.Connection(tenant, "add_line"); c.FixedArgs == nil || e3.kiff.PatchTries != tries+1 {
		t.Fatalf("the next stamp asked KIFF %d times, want the one it refused alone", e3.kiff.PatchTries-tries)
	}
}

// grantWritesRefused is a store that refuses every write of a grant's record, as one another write beat would be.
type grantWritesRefused struct{ store.KV }

func (k grantWritesRefused) Put(ctx context.Context, it store.Item, c store.Cond) error {
	if strings.HasPrefix(it.SK, "GRANT#") {
		return store.ErrCondition
	}
	return k.KV.Put(ctx, it, c)
}

// The settings a refresh keeps are saved on the grant before KIFF is told of them, and a save that fails tells KIFF nothing:
// KIFF never holds a setting that the relay wouldn't take back on a call.
//
// Fails when KIFF is told before the save, or told after a save that failed.
func TestSettingsKIFFIsToldAreKeptOnTheGrantFirst(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	g.Request.Connector = &ConnectorRequest{Provider: "composio", Toolkit: "googlesheets"}
	req := ToolRequest{Tool: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND", Name: "add_row",
		Arguments: map[string]Argument{"values": {Path: "values", Type: "array"}},
		Fixed:     map[string]json.RawMessage{"insertDataOption": json.RawMessage(`"INSERT_ROWS"`)}}
	g.Tools = append(g.Tools, GrantedTool{ToolRequest: req, InputSchema: req.schema(), Connector: &connector.Tool{Slug: req.Tool, Toolkit: "googlesheets"}})
	e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: "add_row", Tool: "add_row", URL: g.Audience}})
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-fixed-args-4"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.s.KV = grantWritesRefused{e.s.KV}
	e.s.refreshRegistration(ctx, g)
	if c, _ := e.kiff.Connection(tenant, "add_row"); c.FixedArgs != nil || e.kiff.PatchTries != 0 {
		t.Fatalf("KIFF was told %s (%d PATCHes) though the grant didn't keep it", c.FixedArgs, e.kiff.PatchTries)
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != "app-pins-fixed-args-4" {
		t.Fatalf("stamped though nothing was told: %+v, %v", rec, err)
	}
}

// siblingOfGrant saves a copy of g under id, a connection of its own on the same account.
func siblingOfGrant(t *testing.T, e *env, g *Grant, id string) *Grant {
	t.Helper()
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	var c Grant
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	c.ID, c.Request.Grant, c.ver = id, id, 0
	if err := e.s.saveGrant(context.Background(), &c); err != nil {
		t.Fatal(err)
	}
	return &c
}

// Registrations go to KIFF two at once, for every account together, whatever reads start them and however many copies of
// planque answer those reads: each refresh takes a slot in the table, a lease for as long as a refresh may take, and with none
// free tells KIFF nothing now, so the next call or read does. A read of an account's connections that fanned out to sixty
// refreshes at once failed a burst of KIFF's writes, and every one failed came back at the next such read.
//
// Fails when a refresh tells KIFF without a slot, keeps its slot once it ends, or frees one it no longer holds.
func TestRegistrationsGoToKIFFAFewAtOnce(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	at := time.Now()
	e.s.Now = func() time.Time { return at }
	var gs []*Grant
	for i := range 10 {
		c := siblingOfGrant(t, e, g, fmt.Sprintf("grt_slot_%02d", i))
		if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(c.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		gs = append(gs, c)
	}
	stamped := func() int {
		n := 0
		for _, c := range gs {
			var rec registrationRecord
			if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(c.ID), &rec); err == nil && rec.Version == kiffRegistration {
				n++
			}
		}
		return n
	}
	// Two refreshes hold both slots: a third tells KIFF nothing, and says it's left for the next call, read or pass.
	var held []func()
	for range registrationSlots {
		free, ok := e.s.registrationSlot(ctx)
		if !ok {
			t.Fatal("a slot wasn't free with none taken")
		}
		held = append(held, free)
	}
	if !e.s.refreshRegistration(ctx, gs[0]) || stamped() != 0 {
		t.Fatalf("a refresh told KIFF with both slots held: %d stamped", stamped())
	}
	// Another account's wait too: the bound is KIFF's, for everybody.
	if _, ok := e.s.registrationSlot(ctx); ok {
		t.Fatal("a slot was free inside the leases")
	}
	// A refresh that ends gives its slot back at once: the next goes on, with no wait for its lease.
	held[0]()
	if e.s.refreshRegistration(ctx, gs[0]) || stamped() != 1 {
		t.Fatalf("a freed slot wasn't taken: %d stamped", stamped())
	}
	// One after another, each gives back its slot: all are told, never more than the slots at once.
	for _, c := range gs[1:] {
		e.s.refreshRegistration(ctx, c)
	}
	if n := stamped(); n != len(gs) {
		t.Fatalf("%d of %d told one after another", n, len(gs))
	}
	// A slot whose lease ran out, and that another took, is never freed under it by the first.
	held[1]()
	held = held[:0]
	for range registrationSlots {
		free, ok := e.s.registrationSlot(ctx)
		if !ok {
			t.Fatal("slots not free after their refreshes ended")
		}
		held = append(held, free)
	}
	at = at.Add(registrationTimeout + registrationRecordTimeout + time.Second)
	late, ok := e.s.registrationSlot(ctx)
	if !ok {
		t.Fatal("a slot whose lease ran out wasn't taken")
	}
	_ = late
	held[0]()
	held[1]()
	n := 0
	for range registrationSlots {
		if _, ok := e.s.registrationSlot(ctx); ok {
			n++
		}
	}
	if n != registrationSlots-1 {
		t.Fatalf("%d slots free after the first refreshes ended late, want %d: one was freed under the refresh that took it", n, registrationSlots-1)
	}
}

// A tool whose yes or no KIFF won't take beside the settings it keeps is told the rest of its update all the same: its
// settings stay as KIFF took them before, a vendor's hint that has turned true still reaches KIFF, and KIFF is never told
// that a call's own arguments are all the vendor gets. Without that, each
// later update would carry the refused yes or no again and be refused whole.
//
// Fails when a 409 keeps the whole update from KIFF.
func TestAYesOrNoKIFFRefusesStillLetsTheRestOfAnUpdateThrough(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	g.Request.Connector = &ConnectorRequest{Provider: "composio", Toolkit: "googlecalendar"}
	req := ToolRequest{Tool: "GOOGLECALENDAR_CREATE_EVENT", Name: "book",
		Arguments: map[string]Argument{"summary": {Path: "summary", Type: "string"}, "start_datetime": {Path: "start_datetime", Type: "string"}},
		Fixed:     map[string]json.RawMessage{"calendar_id": json.RawMessage(`"primary"`), "send_updates": json.RawMessage(`"none"`), "create_meeting_room": json.RawMessage(`true`)}}
	book := GrantedTool{ToolRequest: req, InputSchema: req.schema(), Settings: plainSettings(req), Connector: &connector.Tool{Slug: req.Tool, Toolkit: "googlecalendar"}}
	book.DestructiveHint = true
	g.Tools = append(g.Tools, book)
	const before = `{"calendar_id":"primary","send_updates":"none"}`
	e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: book.Name, Tool: book.Name, URL: g.Audience, FixedArgs: json.RawMessage(before)}})
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-fixed-args-6", Kept: true}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.s.refreshRegistration(ctx, g)
	c, _ := e.kiff.Connection(tenant, book.Name)
	if string(c.FixedArgs) != before || !c.DestructiveHint {
		t.Fatalf("KIFF holds %s, destructive hint %v: want its settings as they were, and the vendor's hint", c.FixedArgs, c.DestructiveHint)
	}
	// planque still adds the yes or no KIFF refused, so KIFF is never told that what a call sends is all the vendor gets.
	if c.VendorArgs {
		t.Fatal("KIFF is told a call's own arguments are all the vendor gets, beside a yes or no it refused")
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration || rec.Refused[book.Name] == "" {
		t.Fatalf("record %+v (%v): want the stamp moved, and the whole update kept as refused", rec, err)
	}
	tries := e.kiff.PatchTries
	e.s.refreshRegistration(ctx, g)
	if e.kiff.PatchTries != tries {
		t.Fatalf("asked again: %d PATCHes, was %d", e.kiff.PatchTries, tries)
	}
}

// A grant that can never be told costs one round of the table in each retry, and the pass ends after passRounds rounds,
// so it never reads the whole table on every run for ever. A run with too little time left before its own end reads
// nothing, so its place is never lost to the run being cut short.
//
// Fails when a round starts before the retry is due, when the rounds never end, or when a run starts a page it can't
// finish before its end.
func TestThePassEndsWhereAGrantCanNeverBeTold(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	at := time.Now()
	e.s.Now = func() time.Time { return at }
	c := siblingOfGrant(t, e, g, "grt_older_never")
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(c.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.kiff.RefusePatch = http.StatusServiceUnavailable
	place := func() (p registrationPass) {
		t.Helper()
		if _, err := getDoc(ctx, e.s.KV, registrationPassItem.PK, registrationPassItem.SK, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Too little time left in the run: nothing is read, and no place is written.
	short, cancel := context.WithTimeout(ctx, passLast/2)
	tries := e.kiff.PatchTries
	e.s.passRegistrations(short)
	cancel()
	if e.kiff.PatchTries != tries {
		t.Fatalf("a run with %s left told KIFF %d times", passLast/2, e.kiff.PatchTries-tries)
	}
	if _, err := getDoc(ctx, e.s.KV, registrationPassItem.PK, registrationPassItem.SK, &registrationPass{}); !errors.Is(err, errNotFound) {
		t.Fatalf("a run with no time left kept a place: %v", err)
	}
	for round := 1; round <= passRounds; round++ {
		e.s.passRegistrations(ctx)
		if p := place(); p.Rounds != round || p.Done != (round == passRounds) {
			t.Fatalf("round %d: %+v", round, p)
		}
		// Before the retry is due no round starts, and KIFF isn't asked.
		tries := e.kiff.PatchTries
		e.s.passRegistrations(ctx)
		if e.kiff.PatchTries != tries || place().Rounds != round {
			t.Fatalf("round %d started again before its retry: %+v", round, place())
		}
		at = at.Add(registrationRetry + time.Minute)
	}
	tries = e.kiff.PatchTries
	e.s.passRegistrations(ctx)
	if e.kiff.PatchTries != tries {
		t.Fatalf("the pass went on after its last round: %+v", place())
	}
}

// staleScan answers a page of the table as it was when it was made, as a read of a page a moment old does.
type staleScan struct {
	store.KV
	page []store.Item
}

func (k staleScan) ScanPage(context.Context, string, string, int) ([]store.Item, string, error) {
	return k.page, "", nil
}

// The pass reads each grant again as it stands before KIFF is told: one the page shows connected and that has been
// disconnected since is never told.
//
// Fails when the pass tells KIFF of the grant as the table's page had it.
func TestThePassTellsAGrantAsItStandsNotAsThePageHadIt(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	c := siblingOfGrant(t, e, g, "grt_older_gone")
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(c.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	page, _, err := e.s.KV.ScanPage(ctx, "GRANT#", "", 1000)
	if err != nil {
		t.Fatal(err)
	}
	c, err = e.s.loadRecord(ctx, tenant, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.Status = StatusDisconnected
	if err := e.s.saveGrant(ctx, c); err != nil {
		t.Fatal(err)
	}
	// The other grants on the page are told as they stand; this one isn't.
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: kiffRegistration}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	kv := e.s.KV
	e.s.KV = staleScan{KV: kv, page: page}
	tries := e.kiff.PatchTries
	e.s.passRegistrations(ctx)
	e.s.KV = kv
	if e.kiff.PatchTries != tries {
		t.Fatalf("a grant disconnected since the page was read was told to KIFF %d times", e.kiff.PatchTries-tries)
	}
}

// KIFF is told a grant's tools by what a person's yes rests on: one that moves an amount before a read, whatever the
// grant's order, and two of a kind in the grant's own order.
func TestAGrantsToolsAreToldWritesFirst(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	slices.Reverse(g.Tools)
	if g.Tools[0].Name != "list_charges" {
		t.Fatalf("the grant's order: %v", g.Tools)
	}
	e.s.refreshRegistration(ctx, g)
	if got := strings.Join(e.kiff.PatchOrder, ","); got != "create_refund,list_charges" {
		t.Fatalf("told in the order %s", got)
	}
	both := slices.Clone(g.Tools)
	for i := range both {
		both[i].ReadOnly, both[i].AmountArg = false, ""
	}
	if got := toldInOrder(both); got[0].Name != "list_charges" || got[1].Name != "create_refund" {
		t.Fatalf("two of a kind out of the grant's order: %s, %s", got[0].Name, got[1].Name)
	}
}

// A connection signed out at an older stamp, while the pass of this version went round and was done without it, is told to
// KIFF as it's connected again, before its first call: else that call is the first to meet what KIFF doesn't know, and a
// value the connection fixes goes unsigned. Where KIFF can't be told then, the pass goes round the table once more.
//
// Fails when a sign-in again tells KIFF nothing, or leaves the pass done with the connection untold.
func TestAConnectionConnectedAgainIsToldToKIFFAtOnce(t *testing.T) {
	for _, kiffDown := range []bool{false, true} {
		e := newEnv(t)
		g := e.connect()
		ctx := context.Background()
		read := stripeReadPinned(stripeListInvoices)
		g.Tools = append(g.Tools, read)
		if err := e.s.saveGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
		e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: read.Name, Tool: read.Name, URL: g.Audience}})
		if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		// The pass of this version went round while it was signed out, and is done.
		if err := putDoc(ctx, e.s.KV, registrationPassItem, registrationPass{Version: kiffRegistration, Done: true, Rounds: 1}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		tok, it, _ := e.s.openToken(ctx, g)
		tok.Expiry = time.Now().Add(-time.Second)
		_ = e.s.storeToken(ctx, g, tok, &it.Ver)
		e.vendor.SignOut()
		if res, _ := e.kiff.Call(ctx, "k_taf", "list_charges", map[string]any{}); !strings.Contains(string(res.Result), "signs in to") {
			t.Fatalf("a call after the vendor signed out: %s", res.Result)
		}
		now, _ := e.s.loadGrant(ctx, tenant, g.ID)
		// Signed out before any call or pass told KIFF: the call above may have, so its older stamp is put back, and KIFF's
		// copy of the tool as it stood before.
		if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: read.Name, Tool: read.Name, URL: g.Audience}})
		tries := e.kiff.PatchTries
		if kiffDown {
			e.kiff.RefusePatch = http.StatusServiceUnavailable
		}
		time.Sleep(1100 * time.Millisecond)
		if st, out := e.approveAndSignIn(g.ID, now.Digest); st != 200 || out["status"] != StatusConnected {
			t.Fatalf("reconnect: %d %v", st, out)
		}
		var rec registrationRecord
		_, _ = getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec)
		var at registrationPass
		_, _ = getDoc(ctx, e.s.KV, registrationPassItem.PK, registrationPassItem.SK, &at)
		c, _ := e.kiff.Connection(tenant, read.Name)
		switch {
		case e.kiff.PatchTries == tries:
			t.Fatalf("connected again, kiff down %v: KIFF wasn't asked", kiffDown)
		case !kiffDown && (string(c.FixedArgs) != `{"stripe_api_operation_id":"GetInvoices"}` || rec.Version != kiffRegistration || !at.Done):
			t.Fatalf("connected again: KIFF holds %s, stamp %q, pass %+v", c.FixedArgs, rec.Version, at)
		case kiffDown && (rec.Version == kiffRegistration || at.Done || at.Version != kiffRegistration):
			t.Fatalf("connected again with KIFF down: stamp %q, pass %+v; want the pass round again", rec.Version, at)
		}
	}
}

// KIFF takes an update whole or not at all, and keeps a fixed value as it first took it. A tool whose fixed value KIFF
// refuses still has its pins told, alone, with no fixed value and no app's name, so the values planque fixes are signed
// at its calls; what KIFF refused stays as KIFF has it, and the pins alone are asked once.
//
// Fails when a refused update leaves the pins untold, or when the pins alone carry anything KIFF refused.
func TestAToolWhoseFixedValueKIFFRefusesHasItsPinsToldAlone(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	read := stripeReadPinned(stripeListInvoices)
	g.Tools = append(g.Tools, read)
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	pins := toolPins(g, read)
	if len(pins) == 0 {
		t.Fatal("the tool has no pins to tell")
	}
	kept := `{"stripe_api_operation_id":"GetInvoicesOlder"}`
	e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: read.Name, Tool: read.Name, URL: g.Audience, FixedArgs: json.RawMessage(kept), AppName: "Kept"}})
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	tries := e.kiff.PatchTries
	e.s.passRegistrations(ctx)
	c, _ := e.kiff.Connection(tenant, read.Name)
	if string(c.FixedArgs) != kept || c.AppName != "Kept" {
		t.Fatalf("KIFF holds %s for %q, want what it kept: the pins alone asked for more", c.FixedArgs, c.AppName)
	}
	got, _ := json.Marshal(c.VendorPins)
	want, _ := json.Marshal(pins)
	if string(got) != string(want) {
		t.Fatalf("KIFF holds pins %s, want %s", got, want)
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration || rec.Refused[read.Name] == "" {
		t.Fatalf("the record: %+v %v; want this version, with the refusal said", rec, err)
	}
	// The whole update, then the pins alone: no more.
	n := 0
	for _, name := range e.kiff.PatchOrder {
		if name == read.Name {
			n++
		}
	}
	if n != 2 || e.kiff.PatchTries-tries < 2 {
		t.Fatalf("%d PATCHes for %s, want the whole one and the pins alone", n, read.Name)
	}
}

// A connection connected again has the pass of this version go round once more: from the start where it was done, and once
// more after the round under way where it isn't, its place kept; another version's pass isn't touched.
//
// Fails when a pass part-way through ends its round without coming back, or a done one stays done.
func TestThePassGoesRoundAgainForAConnectionConnectedAgain(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		at, want registrationPass
	}{
		{"done", registrationPass{Version: kiffRegistration, Done: true, Rounds: 2, Cursor: ""}, registrationPass{Version: kiffRegistration}},
		{"part-way", registrationPass{Version: kiffRegistration, Cursor: "GRANT#p5", Rounds: 1}, registrationPass{Version: kiffRegistration, Cursor: "GRANT#p5", Rounds: 1, Again: true}},
		{"going round again", registrationPass{Version: kiffRegistration, Cursor: "GRANT#p5", Again: true}, registrationPass{Version: kiffRegistration, Cursor: "GRANT#p5", Again: true}},
		{"another version", registrationPass{Version: "app-pins-fixed-args-1", Done: true}, registrationPass{Version: "app-pins-fixed-args-1", Done: true}},
	} {
		if err := putDoc(ctx, e.s.KV, registrationPassItem, c.at, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		e.s.passAgain(ctx)
		var got registrationPass
		if _, err := getDoc(ctx, e.s.KV, registrationPassItem.PK, registrationPassItem.SK, &got); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v %v, want %+v", c.name, got, err, c.want)
		}
	}
}

// A tool KIFF answered "not yours" at stamp 8 was kept in Sent with the digest of what it didn't take. At 9 it isn't read
// as taken: a tool that fixes a value is asked once more, and while KIFF still says 403 it isn't pinned, so its call goes as
// before, unsigned and logged, and is never refused for pins KIFF never held.
//
// Fails when an older record's equal digest marks the tool's pins taken.
func TestAToolKIFFNeverTookIsntReadAsPinnedFromAnOlderRecord(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []map[string]any{{"tool": "create_refund", "title": "Refund a charge", "name": "create_refund", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2},
			{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true,
				"fixed_arguments": map[string]any{"metadata": map[string]any{"source": "desk"}}, "arguments": map[string]any{"customer": map[string]any{"path": "customer", "type": "string"}}}}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.approveAndSignIn(id, out["digest"].(string)); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("confirm: %d %v", st, out)
	}
	ctx := t.Context()
	g, err := e.s.loadGrant(ctx, tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	charges := g.Tools[slices.IndexFunc(g.Tools, func(t GrantedTool) bool { return t.Name == "list_charges" })]
	if !fixesAValue(toolPins(g, charges)) {
		t.Fatal("the tool fixes no value")
	}
	reg := store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}
	older := func(v string) {
		if err := putDoc(ctx, e.s.KV, reg, registrationRecord{Version: v}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	asked := func() (n int) {
		for _, name := range e.kiff.PatchOrder {
			if name == "list_charges" {
				n++
			}
		}
		return n
	}
	e.kiff.RefuseTool = map[string]int{"list_charges": 403}
	// Stamp 8, KIFF saying it isn't planque's.
	was := kiffRegistration
	kiffRegistration = "app-pins-fixed-args-8"
	older("app-pins-fixed-args-7")
	e.s.refreshRegistration(ctx, g)
	kiffRegistration = was
	var rec registrationRecord
	if _, err := getDoc(ctx, e.s.KV, reg.PK, reg.SK, &rec); err != nil || rec.Version != "app-pins-fixed-args-8" || rec.Sent["list_charges"] == "" {
		t.Fatalf("at 8: %+v %v", rec, err)
	}
	// Stamp 9: asked once more, KIFF says 403 again, and it isn't pinned.
	before := asked()
	g, _ = e.s.loadGrant(ctx, tenant, id)
	e.s.refreshRegistration(ctx, g)
	rec = registrationRecord{}
	if _, err := getDoc(ctx, e.s.KV, reg.PK, reg.SK, &rec); err != nil || rec.Version != kiffRegistration || rec.Pinned["list_charges"] || asked() != before+1 {
		t.Fatalf("at 9: %+v %v, asked %d more", rec, err, asked()-before)
	}
	// Its call with no pins signed goes, as before.
	args := map[string]any{"customer": "cus_1", IdempotencyArg: "op_never_taken"}
	permit := e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "list_charges", Sub: "agt_taf", Op: "op_never_taken", Args: mustJSON(args)})
	if out := e.relayCall(g, "list_charges", args, permit); strings.Contains(out, CodePinMismatch) || !strings.Contains(out, "ch_customer_1") {
		t.Fatalf("a call on a tool KIFF never took: %s", out)
	}
}
