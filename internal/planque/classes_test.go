package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/kiff"
)

// A tool is read-only only where KIFF classes it a read: the provider's tag
// is a hint KIFF reads, never planque's mark. A tool KIFF classes a write,
// whatever its tag, isn't one; nor is any tool when KIFF doesn't answer.
func TestPlanqueMarksReadOnlyOnlyWhatKIFFClassesARead(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ctx := context.Background()
	e.kiff.Classes = map[string]kiff.ToolClass{
		"GMAIL_LIST_MESSAGES": {Class: "read", Floor: "read"},
		"GMAIL_GET_RAW":       {Class: "irreversible", Floor: "irreversible"},
		// A conditioned read is a read at approval: KIFF raises the call that
		// sends the argument that hands out a link.
		"WRIKE_LIST_ATTACHMENTS": {Class: "read", Conditioned: true, Floor: "read"},
		// A read KIFF classes only by "unknown is closed" is no read.
		"MONDAY_BOARDS": {Class: "read", Unknown: true, Floor: "irreversible"},
	}
	tools := []connector.Tool{
		{Slug: "GMAIL_LIST_MESSAGES", Toolkit: "gmail", ReadOnly: true},
		{Slug: "GMAIL_GET_RAW", Toolkit: "gmail", ReadOnly: true},
		{Slug: "WRIKE_LIST_ATTACHMENTS", Toolkit: "wrike", ReadOnly: true},
		{Slug: "MONDAY_BOARDS", Toolkit: "monday", ReadOnly: true},
		// Tagged read-only, a read verb first, but its query takes SQL: KIFF's
		// own rule (MayChange's, moved to KIFF) says it isn't a read.
		{Slug: "query_rows", Toolkit: "db", ReadOnly: true, InputSchema: json.RawMessage(`{"type":"object","properties":{"sql":{"type":"string"}}}`)},
		// Not tagged: never a read, whatever its name.
		{Slug: "list_items", Toolkit: "db"},
	}
	e.s.markReads(ctx, tenant, tools)
	want := []bool{true, false, true, false, false, false}
	for i, tl := range tools {
		if tl.ReadOnly != want[i] {
			t.Errorf("%s: read-only %v, want %v", tl.Slug, tl.ReadOnly, want[i])
		}
	}
	// What KIFF was told is the provider's tag, never planque's mark.
	asked := classifyOf(connector.Tool{Slug: "x", ReadOnly: true})
	if !asked.ReadOnlyHint {
		t.Error("the provider's tag isn't sent as the hint")
	}

	// KIFF not answering: nothing is a read.
	e.s.classes = classCache{}
	e.kiff.ClassifyDown = true
	down := []connector.Tool{{Slug: "GMAIL_LIST_MESSAGES", Toolkit: "gmail", ReadOnly: true}}
	e.s.markReads(ctx, tenant, down)
	if down[0].ReadOnly {
		t.Error("a read with KIFF down")
	}
}

// KIFF's classes are kept for an hour under the same class tables: the same
// tool isn't asked twice, and an answer under other tables drops what was
// kept, so a reviewed table's change is read again.
func TestKIFFsClassesAreKeptUnderTheSameTables(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ctx := context.Background()
	read := kiff.ClassifyTool{VendorTool: "GMAIL_LIST_MESSAGES", Name: "GMAIL_LIST_MESSAGES", App: "gmail", ReadOnlyHint: true}
	other := kiff.ClassifyTool{VendorTool: "GMAIL_LIST_LABELS", Name: "GMAIL_LIST_LABELS", App: "gmail", ReadOnlyHint: true}
	if !e.s.readOf(ctx, tenant, read) || e.kiff.Classified != 1 {
		t.Fatalf("first read: asked %d", e.kiff.Classified)
	}
	if !e.s.readOf(ctx, tenant, read) || e.kiff.Classified != 1 {
		t.Fatalf("kept: asked %d", e.kiff.Classified)
	}
	// Another tool's facts are another tool to class.
	changed := read
	changed.Description = "Lists messages, including mutations"
	if e.s.readOf(ctx, tenant, changed) || e.kiff.Classified != 2 {
		t.Fatalf("changed facts: asked %d", e.kiff.Classified)
	}
	// New tables: the next answer drops what was kept under the old ones.
	e.kiff.ClassesVersion = "v2"
	e.s.readOf(ctx, tenant, other)
	if _, kept := e.s.classes.entries[classKey(read)]; kept || e.s.classes.version != "v2" {
		t.Fatalf("kept across tables: version %q", e.s.classes.version)
	}
}

// A vendor server's tool asked for as read-only connects only where KIFF
// classes it a read: the vendor's mark alone, or a read verb, isn't enough.
func TestAVendorServersReadOnlyToolNeedsKIFFsRead(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ctx := context.Background()
	listed := []mcpTool{
		{Name: "list_clients", Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
		{Name: "graphql_query", Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
		{Name: "send_invoice", Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
	}
	g := &Grant{Tenant: tenant, Request: Request{Server: "https://mcp.vendor.example/mcp"}, Audience: "https://relay.example/g1"}
	reads := e.s.mcpReads(ctx, g, listed)
	if !reads["list_clients"] || reads["graphql_query"] || reads["send_invoice"] {
		t.Fatalf("reads: %v", reads)
	}
	if _, why := granted(g, ToolRequest{Tool: "list_clients", Name: "list_clients", ReadOnly: true}, listed, reads["list_clients"]); why != "" {
		t.Errorf("a read KIFF classes one: %s", why)
	}
	for _, name := range []string{"graphql_query", "send_invoice"} {
		if _, why := granted(g, ToolRequest{Tool: name, Name: name, ReadOnly: true}, listed, reads[name]); why == "" {
			t.Errorf("%s granted as a read", name)
		}
	}
}

// A request is classed as asked: the operation it pins and any amount it
// declares reach KIFF, which reads both (a money tool is never a read, a
// broad read pinned to a write isn't one).
func TestARequestIsClassedWithItsOperationAndAmount(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ctx := context.Background()
	listed := []mcpTool{{Name: "stripe_api_read", Annotations: json.RawMessage(`{"readOnlyHint":true}`)}}
	g := &Grant{Tenant: tenant, Request: Request{Server: stripeServer}, Audience: "https://relay.example/g1"}
	pinned := ToolRequest{Tool: "stripe_api_read", Name: "invoices", ReadOnly: true, Fixed: map[string]json.RawMessage{stripeOperation: json.RawMessage(`"PostInvoices"`)}}
	e.s.requestRead(ctx, g, pinned, listed)
	looked := ToolRequest{Tool: "stripe_api_read", Name: "dispute", AmountLookup: &kiff.UnitLookup{}}
	if e.s.requestRead(ctx, g, looked, listed) {
		t.Error("a tool with a declared amount is a read")
	}
	if len(e.kiff.Asked) != 2 || e.kiff.Asked[0].Operation != "PostInvoices" || e.kiff.Asked[0].Money || !e.kiff.Asked[1].Money || e.kiff.Asked[0].App != "stripe" {
		t.Fatalf("asked: %+v", e.kiff.Asked)
	}
	// And a read-only request that declares an amount is refused before KIFF is asked.
	if r := checkTools("agt_taf", []ToolRequest{{Tool: "dispute_read", Name: "dispute_read", ReadOnly: true, AmountLookup: &kiff.UnitLookup{}}}); r == nil || r.Code != refReadOnlyMovesAmount {
		t.Errorf("read-only with an amount lookup: %+v", r)
	}
}

// KIFF takes at most 1,000 tools a classing: a longer listing is asked in
// parts, each answered in the order asked, so a server or toolkit past the
// bound still has its reads.
func TestALongListingIsClassedInParts(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	tools := make([]connector.Tool, kiff.ClassifyMax+1)
	for i := range tools {
		tools[i] = connector.Tool{Slug: fmt.Sprintf("LIST_ROWS_%d", i), Toolkit: "sheets", ReadOnly: true}
	}
	e.s.markReads(context.Background(), tenant, tools)
	if !tools[0].ReadOnly || !tools[kiff.ClassifyMax].ReadOnly || e.kiff.Classified != kiff.ClassifyMax+1 {
		t.Fatalf("first %v, last %v, classed %d", tools[0].ReadOnly, tools[kiff.ClassifyMax].ReadOnly, e.kiff.Classified)
	}
}

// Invariant: an app's looks are looks however long its tools' descriptions are
// Category: reliability
// Attack: a few hundred tools whose schemas pass what KIFF reads of one classing (GitHub's): it answered 413, and none was a read
// Refused: they're asked in as many parts as their size takes, answered in order
func TestAHeavyListingIsClassedInParts(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	schema := json.RawMessage(`{"type":"object","description":"` + strings.Repeat("a", 60<<10) + `"}`)
	tools := make([]connector.Tool, 120) // 7 MB
	for i := range tools {
		tools[i] = connector.Tool{Slug: fmt.Sprintf("LIST_ROWS_%d", i), Toolkit: "sheets", ReadOnly: true, InputSchema: schema}
	}
	if _, answered := e.s.markReads(context.Background(), tenant, tools); !answered {
		t.Fatal("KIFF didn't answer for them")
	}
	for i := range tools {
		if !tools[i].ReadOnly {
			t.Fatalf("tool %d isn't a read", i)
		}
	}
	if e.kiff.Classified != len(tools) {
		t.Fatalf("classed %d of %d", e.kiff.Classified, len(tools))
	}
}

// A tool is read-only only on KIFF's answer for that tool, under one set of
// tables: answers in another order, or a listing whose parts were answered
// under different tables, mark nothing.
func TestOnlyKIFFsAnswerForThatToolUnderOneTableMarksARead(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ctx := context.Background()
	e.kiff.ClassesSwapped = true
	two := []connector.Tool{{Slug: "LIST_ROWS", Toolkit: "sheets", ReadOnly: true}, {Slug: "GET_ROW", Toolkit: "sheets", ReadOnly: true}}
	e.s.markReads(ctx, tenant, two)
	if two[0].ReadOnly || two[1].ReadOnly {
		t.Fatalf("swapped answers marked a read: %+v", two)
	}
	e = newEnv(t)
	e.enrol()
	e.kiff.ClassesVersionLater = true
	long := make([]connector.Tool, kiff.ClassifyMax+1)
	for i := range long {
		long[i] = connector.Tool{Slug: fmt.Sprintf("LIST_ITEMS_%d", i), Toolkit: "sheets", ReadOnly: true}
	}
	e.s.markReads(ctx, tenant, long)
	if long[0].ReadOnly || long[kiff.ClassifyMax].ReadOnly {
		t.Fatal("parts under two tables marked a read")
	}
}

// With planque's own class hold gone, a managed tool of every class it held
// (delete, share, send-to-many, money, bulk, unplaced) reaches KIFF as the
// vendor lists it, and is read-only only on KIFF's word. Vendor-hinted
// read-only, none of the five that act is a read; the unplaced one, which no
// rule knows, is floored at read by KIFF (the person may say it only reads at
// setup) and otherwise asks on each call, as KIFF's class says.
func TestEveryClassPlanqueHeldIsKIFFsToDecide(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	ctx := context.Background()
	acts := []connector.Tool{
		{Slug: "DESK_DELETE_TICKET", Toolkit: "desk", ReadOnly: true},       // delete
		{Slug: "DESK_SHARE_VIEW", Toolkit: "desk", ReadOnly: true},          // share
		{Slug: "DESK_SEND_CAMPAIGN", Toolkit: "desk", ReadOnly: true},       // send-to-many
		{Slug: "DESK_REFUND_PAYMENT", Toolkit: "desk", ReadOnly: true},      // money
		{Slug: "DESK_ARCHIVE_ALL_TICKETS", Toolkit: "desk", ReadOnly: true}, // bulk
	}
	if _, answered := e.s.markReads(ctx, tenant, acts); !answered {
		t.Fatal("KIFF didn't answer")
	}
	for _, tl := range acts {
		if tl.ReadOnly {
			t.Errorf("%s: read-only", tl.Slug)
		}
	}
	// What KIFF was asked carries the vendor's hint, and nothing of planque's.
	for _, a := range e.kiff.Asked[:len(acts)] {
		if !a.ReadOnlyHint || a.App != "desk" {
			t.Errorf("asked %+v", a)
		}
	}
	// Unplaced: KIFF's answer, whichever it is, stands.
	e.kiff.Classes = map[string]kiff.ToolClass{"DESK_FROBNICATE": {Class: "irreversible", Unknown: true, Floor: "read"}}
	unplaced := []connector.Tool{{Slug: "DESK_FROBNICATE", Toolkit: "desk", ReadOnly: true}}
	e.s.markReads(ctx, tenant, unplaced)
	if !unplaced[0].ReadOnly {
		t.Error("an unplaced tool KIFF floors at read isn't one")
	}
	e.s.classes = classCache{}
	e.kiff.Classes["DESK_FROBNICATE"] = kiff.ToolClass{Class: "irreversible", Unknown: true, Floor: "irreversible"}
	e.s.markReads(ctx, tenant, unplaced)
	if unplaced[0].ReadOnly {
		t.Error("an unplaced tool KIFF floors above read is one")
	}
}

// With no answer from KIFF's classing, no managed tool is found, listed or
// asked for: planque serves none on its own reading, so "KIFF didn't answer"
// is never "served".
func TestNoManagedToolIsServedWithoutKIFFsAnswer(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.search = true
	e.s.classes = classCache{}
	e.kiff.ClassifyDown = true
	if _, err := e.s.toolDefinitions(context.Background(), tenant, "composio", "desk_demo", []string{"DESK_DEMO_SEARCH"}); err != errNoKIFFClasses {
		t.Errorf("a request's definitions: %v", err)
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?q=tickets", nil, nil, "k_setup"); st != http.StatusServiceUnavailable {
		t.Fatalf("catalog search: %d %v", st, out)
	}
	// The grant's own catalog, which the taf picks its tools from: none listed.
	id := listConnector(t, e, f)
	e.s.classes = classCache{}
	e.kiff.ClassifyDown = true
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id+"/catalog", nil, nil, "k_setup"); st != http.StatusServiceUnavailable {
		t.Errorf("the grant's catalog: %d %v", st, out)
	}
	// Once it answers, the same search and catalog find them.
	e.kiff.ClassifyDown = false
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/grants/"+id+"/catalog", nil, nil, "k_setup"); st != http.StatusOK {
		t.Errorf("the grant's catalog, KIFF answering: %d %v", st, out)
	}
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/tools?q=tickets", nil, nil, "k_setup"); st != http.StatusOK {
		t.Fatalf("catalog search, KIFF answering: %d %v", st, out)
	}
}

// With no KIFF client at all, nothing is answered: no managed tool is
// served, and none is a read.
func TestNoKIFFClientServesNoManagedTool(t *testing.T) {
	e, f := newConnectorFixture(t)
	f.search = true
	e.s.classes = classCache{}
	e.s.KIFF = nil
	tools := []connector.Tool{{Slug: "DESK_DEMO_SEARCH", Toolkit: "desk_demo", ReadOnly: true}}
	if _, answered := e.s.markReads(context.Background(), tenant, tools); answered || tools[0].ReadOnly {
		t.Fatalf("no KIFF: answered or a read: %+v", tools[0])
	}
	if _, err := e.s.toolDefinitions(context.Background(), tenant, "composio", "desk_demo", []string{"DESK_DEMO_SEARCH"}); err != errNoKIFFClasses {
		t.Fatalf("no KIFF, a request's definitions: %v", err)
	}
}

// A managed app's tool is classed by its provider's name after the yes as before it: listed by planque's alias, it's still
// asked of KIFF as the catalog asked it, so a read KIFF knows by name connects as the read it was approved as.
func TestAManagedToolIsClassedByItsProvidersNameAtConnect(t *testing.T) {
	// Three apps, two of them never tried by hand: a read, a row added to a sheet, and a page made in a notes app. Each is
	// asked of KIFF by the provider's own name for it, never by the alias the connection lists it under, so KIFF classes
	// the call by what it does (a row added isn't a delete, a list isn't irreversible).
	for _, c := range []struct {
		tool  connector.Tool
		class string
		read  bool
	}{
		{connector.Tool{Slug: "GOOGLECALENDAR_EVENTS_LIST", Toolkit: "googlecalendar", Name: "List events", ReadOnly: true}, "read", true},
		{connector.Tool{Slug: "GOOGLESHEETS_SPREADSHEETS_VALUES_APPEND", Toolkit: "googlesheets", Name: "Append values"}, "write", false},
		{connector.Tool{Slug: "NOTION_CREATE_NOTION_PAGE", Toolkit: "notion", Name: "Create a page"}, "write", false},
	} {
		t.Run(c.tool.Slug, func(t *testing.T) {
			e := newEnv(t)
			e.enrol()
			ctx := context.Background()
			e.kiff.Classes = map[string]kiff.ToolClass{c.tool.Slug: {Class: c.class, Floor: c.class}}
			d := c.tool
			g := &Grant{Tenant: tenant, Request: Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: d.Toolkit, Tools: []connector.Tool{d}}}}
			annotations, _ := json.Marshal(map[string]bool{"readOnlyHint": d.ReadOnly})
			listed := []mcpTool{{Name: d.Alias(), Title: d.Name, Annotations: annotations}}
			if got := e.s.mcpClassify(g, listed[0]); got.VendorTool != d.Slug || got.Name != d.Slug {
				t.Fatalf("asked of KIFF as %q / %q, want the provider's name %q", got.VendorTool, got.Name, d.Slug)
			}
			if got := e.s.requestRead(ctx, g, ToolRequest{Tool: d.Alias(), ReadOnly: d.ReadOnly}, listed); got != c.read {
				t.Fatalf("taken as a read: %v, want %v (KIFF's class %s)", got, c.read, c.class)
			}
		})
	}
}
