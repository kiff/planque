package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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

// The account's connections list, which tafs cloud reads when a conversation
// with Coach starts and when Connect opens, refreshes each connected grant it
// reads the same way: so opening the app is enough, with no call, no Card and
// no reconnect. A grant already stamped isn't sent again.
//
// Fails when the connections list doesn't refresh.
func TestTheConnectionsListGivesAnOlderNarrowedReadItsOperation(t *testing.T) {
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
	path := "/v1/accounts/" + tenant + "/connections"
	if st, _ := e.do("GET", path, nil, nil, "k_setup"); st != http.StatusOK {
		t.Fatalf("connections: %d", st)
	}
	if c, _ := e.kiff.Connection(tenant, read.Name); string(c.FixedArgs) != `{"stripe_api_operation_id":"GetInvoices"}` {
		t.Fatalf("KIFF holds %s after the connections were read, want the grant's own operation", c.FixedArgs)
	}
	tries := e.kiff.PatchTries
	if st, _ := e.do("GET", path, nil, nil, "k_setup"); st != http.StatusOK || e.kiff.PatchTries != tries {
		t.Fatalf("read again: %d, %d PATCHes, was %d", st, e.kiff.PatchTries, tries)
	}
}

// The connections list refreshes its older grants together, so it waits for
// one refresh at most, not one per grant: two older grants whose PATCHes are
// slow at KIFF answer in about the time of one, both stamped.
//
// Fails when the list refreshes its grants one after another.
func TestTheConnectionsListRefreshesItsOlderGrantsTogether(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	read := stripeReadPinned(stripeListInvoices)
	g.Tools = append(g.Tools, read)
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	other := *g
	other.ID, other.ver = g.ID+"b", 0
	if err := e.s.saveGrant(ctx, &other); err != nil {
		t.Fatal(err)
	}
	e.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: read.Name, Tool: read.Name, URL: g.Audience}})
	for _, id := range []string{g.ID, other.ID} {
		if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(id)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	// One grant's refresh takes about 1.2 s, well inside registrationTimeout.
	one := 1200 * time.Millisecond
	e.kiff.PatchSlow = one / time.Duration(len(g.Tools))
	start := time.Now()
	if st, _ := e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, "k_setup"); st != http.StatusOK {
		t.Fatalf("connections: %d", st)
	}
	if took := time.Since(start); took > one*3/2 {
		t.Fatalf("the list took %v for two older grants of about %v each: refreshed one after another", took, one)
	}
	for _, id := range []string{g.ID, other.ID} {
		var rec registrationRecord
		if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(id), &rec); err != nil || rec.Version != kiffRegistration {
			t.Fatalf("%s not stamped: %+v %v", id, rec, err)
		}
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

// From the stamp before what was sent was kept, a grant tells KIFF only its tools that have settings: one with none is stamped
// with no call to KIFF at all. And a try that KIFF took halfway goes on with the rest: a tool it took isn't told again.
//
// Fails when a stamp moved tells KIFF every tool of every grant, or a try that stopped halfway begins again from the start.
func TestAStampMovedTellsKIFFOnlyWhatChanged(t *testing.T) {
	ctx := context.Background()
	stampAt := func(e *env, g *Grant, v string) {
		t.Helper()
		if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: v}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	// Nothing new: stamped, and KIFF isn't asked.
	e := newEnv(t)
	g := e.connect()
	stampAt(e, g, stampBeforeSent)
	e.s.refreshRegistration(ctx, g)
	var rec registrationRecord
	if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != kiffRegistration || len(rec.Sent) != len(g.Tools) {
		t.Fatalf("a grant with nothing new: %+v, %v", rec, err)
	}
	if e.kiff.PatchTries != 0 {
		t.Fatalf("a grant with nothing new asked KIFF %d times", e.kiff.PatchTries)
	}

	// Two tools with settings, KIFF refusing one for now: the other is taken and remembered, and the next try tells only
	// the one refused.
	e2 := newEnv(t)
	g2 := e2.connect()
	g2.Request.Connector = &ConnectorRequest{Provider: "composio", Toolkit: "googlesheets"}
	for _, name := range []string{"add_row", "add_line"} {
		req := ToolRequest{Tool: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND", Name: name,
			Arguments: map[string]Argument{"values": {Path: "values", Type: "array"}},
			Fixed:     map[string]json.RawMessage{"insertDataOption": json.RawMessage(`"INSERT_ROWS"`)}}
		g2.Tools = append(g2.Tools, GrantedTool{ToolRequest: req, InputSchema: req.schema(), Connector: &connector.Tool{Slug: req.Tool, Toolkit: "googlesheets"}})
		e2.kiff.Add(fakes.Connection{Tenant: tenant, Connection: kiff.Connection{Name: name, Tool: name, URL: g2.Audience}})
	}
	stampAt(e2, g2, stampBeforeSent)
	e2.kiff.RefuseTool = map[string]int{"add_line": 503}
	e2.s.refreshRegistration(ctx, g2)
	if c, _ := e2.kiff.Connection(tenant, "add_row"); c.FixedArgs == nil {
		t.Fatal("the tool KIFF takes isn't told")
	}
	tries := e2.kiff.PatchTries
	if tries != 2 {
		t.Fatalf("%d PATCHes, want the two tools with settings alone", tries)
	}
	e2.kiff.RefuseTool = nil
	later := time.Now().Add(registrationRetry + time.Minute)
	e2.s.Now = func() time.Time { return later }
	stored, _ := e2.s.loadGrant(ctx, tenant, g2.ID)
	e2.s.refreshRegistration(ctx, stored)
	if e2.kiff.PatchTries != tries+1 {
		t.Fatalf("the next try asked KIFF %d times, want the one it refused alone", e2.kiff.PatchTries-tries)
	}
	if c, _ := e2.kiff.Connection(tenant, "add_line"); c.FixedArgs == nil {
		t.Fatal("the tool refused before isn't told on the next try")
	}
	if _, err := getDoc(ctx, e2.s.KV, tenantPK(tenant), skRegistration(g2.ID), &rec); err != nil || rec.Version != kiffRegistration {
		t.Fatalf("after the next try: %+v, %v", rec, err)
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
	if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(g.ID)}, registrationRecord{Version: stampBeforeSent}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.s.KV = grantWritesRefused{e.s.KV}
	e.s.refreshRegistration(ctx, g)
	if c, _ := e.kiff.Connection(tenant, "add_row"); c.FixedArgs != nil || e.kiff.PatchTries != 0 {
		t.Fatalf("KIFF was told %s (%d PATCHes) though the grant didn't keep it", c.FixedArgs, e.kiff.PatchTries)
	}
	var rec registrationRecord
	if _, err := getDoc(ctx, e.s.KV, tenantPK(tenant), skRegistration(g.ID), &rec); err != nil || rec.Version != stampBeforeSent {
		t.Fatalf("stamped though nothing was told: %+v, %v", rec, err)
	}
}

// The connections list waits one bound for its refresh, however many of its grants are older: with KIFF slow, it starts none
// once registrationTimeout has passed, and those it didn't reach are refreshed at the next read. It never waits a refresh for
// each eight grants, which held a list of a hundred connections for most of a minute.
//
// Fails when refreshAll starts every grant and waits for each.
func TestTheListWaitsOneBoundForItsRefresh(t *testing.T) {
	e := newEnv(t)
	g := e.connect()
	ctx := context.Background()
	var gs []*Grant
	for i := range 40 {
		c := siblingOfGrant(t, e, g, fmt.Sprintf("grt_older_%02d", i))
		if err := putDoc(ctx, e.s.KV, store.Item{PK: tenantPK(tenant), SK: skRegistration(c.ID)}, registrationRecord{Version: "app-pins-1"}, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		gs = append(gs, c)
	}
	e.kiff.PatchSlow = time.Second
	start := time.Now()
	e.s.refreshAll(ctx, gs)
	bound := 2*registrationTimeout + registrationRecordTimeout + time.Second
	if took := time.Since(start); took > bound {
		t.Fatalf("the list waited %s for 40 older grants, more than %s", took, bound)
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
