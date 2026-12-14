package planque

import (
	"encoding/json"
	"maps"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
)

// evalAppsAt swaps evalAppKeys for the five fake apps served at base, as the
// production keys name the fake vendor's own, for the test's length.
func evalAppsAt(t *testing.T, base string) *fakes.Vendor {
	t.Helper()
	v, _ := fakes.NewVendorAt(base)
	was := evalAppKeys
	evalAppKeys = map[string]evalApp{
		serverKey(v.SheetsURL()):  was[evalSheetsKey],
		serverKey(v.DeskURL()):    was[evalDeskKey],
		serverKey(v.MailURL()):    was[evalMailKey],
		serverKey(v.BillingURL()): was[evalBillingKey],
		serverKey(v.MCPURL()):     was[evalPaymentsKey],
	}
	wasPayments := evalPaymentsServer
	evalPaymentsServer = serverKey(v.MCPURL())
	t.Cleanup(func() { evalAppKeys, evalPaymentsServer = was, wasPayments })
	return v
}

// The Eval's fake apps are served on their own servers to a named test account,
// and their tools are held everywhere else, for everyone else: a real vendor
// with no row is still held, a row for a fake app's server never serves
// another server, and nothing that sends has a row.
func TestTheEvalsFakeAppsAreServedOnlyOnTheirOwnServersToTestAccounts(t *testing.T) {
	v := evalAppsAt(t, "https://fakevendor.example")
	const test, real = "ten_test", "ten_real"
	// The live floor: every account on K4, and KIFF asking on none (planque's
	// settings since 5 Dec).
	s := &Server{K4All: true, ManagedTestTenants: map[string]bool{test: true}}
	draft := map[string]json.RawMessage{"status": json.RawMessage(`"draft"`)}
	row := func(tool string) ToolRequest {
		if tool == "create_invoice" {
			return ToolRequest{Tool: tool, Fixed: draft}
		}
		return ToolRequest{Tool: tool}
	}
	apps := map[string][]string{
		v.SheetsURL():  {"getSheet", "listRows"},
		v.DeskURL():    {"searchTickets", "fetchTicket", "postReply", "applyLabel"},
		v.MailURL():    {"listMessages", "createDraft"},
		v.BillingURL(): {"list_orders", "create_invoice"},
	}
	const unreviewed = "has no reviewed row"
	n := 0
	for server, tools := range apps {
		for _, tool := range tools {
			n++
			// Served on its own server to a test account, also written as
			// sameServer reads it (case, default port, trailing slash).
			for _, at := range []string{server, strings.ToUpper(server[:8]) + server[8:] + "/", strings.Replace(server, ".example", ".example:443", 1)} {
				if why := s.moneyFloor(test, at, row(tool), nil, true); why != "" {
					t.Fatalf("%s on %s, a test account: held: %s", tool, at, why)
				}
				if s.listedHeld(test, at, tool) {
					t.Fatalf("%s on %s, a test account: not listed", tool, at)
				}
			}
			// Held for any other account, the row and the listing both.
			if why := s.moneyFloor(real, server, row(tool), nil, true); why == "" {
				t.Fatalf("%s on its own server, a real account: %q", tool, why)
			}
			if !s.listedHeld(real, server, tool) {
				t.Fatalf("%s on its own server, a real account: listed", tool)
			}
			// Held on any other server, the test account too: another host, a
			// lookalike (a suffix, another port, another scheme, another path),
			// another app's server, and a real vendor's.
			for _, at := range []string{
				"https://vendor.example.com/v1",
				strings.Replace(server, "fakevendor.example", "fakevendor.example.evil.example", 1),
				strings.Replace(server, "fakevendor.example", "evil-fakevendor.example", 1),
				strings.Replace(server, "fakevendor.example", "fakevendor.example:8443", 1),
				strings.Replace(server, "https://", "http://", 1),
				server + "/more",
				server + "?x=1",
				otherApp(apps, server),
				stripeServer,
			} {
				if why := s.moneyFloor(test, at, row(tool), nil, true); why == "" {
					t.Fatalf("%s on %s, a test account: served", tool, at)
				}
				if at != stripeServer && !s.listedHeld(test, at, tool) {
					t.Fatalf("%s on %s, a test account: listed", tool, at)
				}
			}
		}
	}
	if n != 10 {
		t.Fatalf("%d rows, want 10", n)
	}
	// Nothing that sends, adds or changes a row, or reads a whole message has a
	// row: held on its app's own server, for a test account too.
	for server, tool := range map[string]string{
		v.SheetsURL() + "#a": "appendRow", v.SheetsURL() + "#u": "updateRow", v.MailURL() + "#g": "getMessage",
		v.MailURL() + "#s": "sendMessage", v.MailURL() + "#d": "sendDraft", v.BillingURL(): "send_invoice",
	} {
		server, _, _ = strings.Cut(server, "#")
		if why := s.moneyFloor(test, server, ToolRequest{Tool: tool}, nil, true); why == "" {
			t.Fatalf("%s on its own server, a test account: %q", tool, why)
		}
		if !s.listedHeld(test, server, tool) {
			t.Fatalf("%s: listed", tool)
		}
	}
	// A real vendor's tool with no row is held as before, for the test account
	// too; KIFF's own ask, on K4, still serves it, as it always has.
	sheet := json.RawMessage(`{"type":"object","properties":{"sheet":{"type":"string"}}}`)
	if why := s.moneyFloor(test, "https://mcp.vendor.example/mcp", ToolRequest{Tool: "getSheet"}, sheet, true); !strings.Contains(why, unreviewed) {
		t.Fatalf("a real vendor's getSheet: %q", why)
	}
	asks := &Server{K4All: true, KIFFDenyAll: true}
	if why := asks.moneyFloor(real, "https://mcp.vendor.example/mcp", ToolRequest{Tool: "getSheet"}, sheet, true); why != "" {
		t.Fatalf("KIFF asking: %q", why)
	}
}

// otherApp is a fake app's server other than server.
func otherApp(apps map[string][]string, server string) string {
	for _, k := range slices.Sorted(maps.Keys(apps)) {
		if k != server {
			return k
		}
	}
	return ""
}

// create_invoice keeps a draft only when its grant fixes status to draft: left
// out, the fake billing finalizes the invoice, so it's held unfixed, fixed to
// anything else, or with a value that isn't one string.
func TestCreateInvoiceHasARowOnlyFixedToDraft(t *testing.T) {
	v := evalAppsAt(t, "https://fakevendor.example")
	s := &Server{K4All: true, ManagedTestTenants: map[string]bool{"ten_test": true}}
	for _, c := range []struct {
		name  string
		fixed map[string]json.RawMessage
		held  bool
	}{
		{"fixed to draft", map[string]json.RawMessage{"status": json.RawMessage(`"draft"`)}, false},
		{"fixed to draft, and its order", map[string]json.RawMessage{"status": json.RawMessage(`"draft"`), "order": json.RawMessage(`"ord_1"`)}, false},
		{"status unfixed", nil, true},
		{"only its order fixed", map[string]json.RawMessage{"order": json.RawMessage(`"ord_1"`)}, true},
		{"fixed to finalized", map[string]json.RawMessage{"status": json.RawMessage(`"finalized"`)}, true},
		{"fixed to open", map[string]json.RawMessage{"status": json.RawMessage(`"open"`)}, true},
		{"fixed to Draft", map[string]json.RawMessage{"status": json.RawMessage(`"Draft"`)}, true},
		{"fixed to a list", map[string]json.RawMessage{"status": json.RawMessage(`["draft"]`)}, true},
		{"fixed to null", map[string]json.RawMessage{"status": json.RawMessage(`null`)}, true},
	} {
		why := s.moneyFloor("ten_test", v.BillingURL(), ToolRequest{Tool: "create_invoice", Fixed: c.fixed}, nil, true)
		if (why != "") != c.held {
			t.Fatalf("%s: held %v (%q)", c.name, why != "", why)
		}
	}
	// Listed either way: what's fixed is judged when it's asked for.
	if s.listedHeld("ten_test", v.BillingURL(), "create_invoice") {
		t.Fatal("create_invoice isn't listed")
	}
}

// Each row is one of its fake app's own operations, as the app describes
// itself, so a renamed operation can't leave a row that serves nothing, or a
// row that names another app's tool.
func TestEachEvalRowIsItsFakeAppsOwnOperation(t *testing.T) {
	v, h := fakes.NewVendorAt("https://fakevendor.example")
	described := map[string]string{evalSheetsKey: v.SheetsDescription(), evalDeskKey: v.DeskDescription(), evalMailKey: v.MailDescription(), evalBillingKey: v.BillingDescription()}
	for key, app := range evalAppKeys {
		if key == evalPaymentsKey {
			continue // an MCP server, not an API: TestEachPaymentsRowIsAToolTheFakeLists
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", described[key], nil))
		var doc struct {
			Paths map[string]map[string]struct {
				OperationID string `json:"operationId"`
			} `json:"paths"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("%s: %v", described[key], err)
		}
		ops := map[string]bool{}
		for _, methods := range doc.Paths {
			for _, op := range methods {
				ops[op.OperationID] = true
			}
		}
		for tool := range app {
			if !ops[tool] {
				t.Fatalf("%s isn't an operation of %s (%v)", tool, described[key], slices.Sorted(maps.Keys(ops)))
			}
		}
	}
}

// The production rows: five fake apps, each named by a key fixed in code (never
// a setting, never an address), and exactly the thirteen reviewed tools: only
// create_invoice needs status fixed to draft, only stripe_api_read an
// operation (the one charge read), and only create_refund moves money.
func TestTheEvalsRowsAreFixedInCode(t *testing.T) {
	hexKey := regexp.MustCompile(`^[0-9a-f]{64}$`)
	keys := []string{evalSheetsKey, evalDeskKey, evalMailKey, evalBillingKey, evalPaymentsKey}
	for _, k := range keys {
		if !hexKey.MatchString(k) {
			t.Fatalf("%q isn't a SHA-256 key", k)
		}
	}
	if len(evalAppKeys) != 5 || len(slices.Compact(slices.Sorted(slices.Values(keys)))) != 5 {
		t.Fatalf("%d apps, or two apps share a key", len(evalAppKeys))
	}
	want := map[string]evalApp{
		evalSheetsKey:   {"getSheet": {}, "listRows": {}},
		evalDeskKey:     {"searchTickets": {}, "fetchTicket": {}, "postReply": {}, "applyLabel": {}},
		evalMailKey:     {"listMessages": {}, "createDraft": {}},
		evalBillingKey:  {"list_orders": {}, "create_invoice": {draft: true}},
		evalPaymentsKey: {"list_charges": {}, "stripe_api_details": {unfixed: true}, "stripe_api_read": {operation: "GetChargesCharge"}, "create_refund": {money: true}},
	}
	for k, app := range want {
		if !maps.Equal(evalAppKeys[k], app) {
			t.Fatalf("%s: %v, want %v", k, evalAppKeys[k], app)
		}
	}
}

// serverKey reads an address as sameServer does: one server, one key; another
// server, another key; an address it can't read, none.
func TestServerKeyIsSameServers(t *testing.T) {
	const a = "https://fakevendor.example/billing/v1"
	for _, same := range []string{"HTTPS://FakeVendor.Example/billing/v1", a + "/", "https://fakevendor.example:443/billing/v1", " " + a} {
		if !sameServer(a, same) || serverKey(same) != serverKey(a) {
			t.Fatalf("%s: a different key", same)
		}
	}
	for _, other := range []string{"https://fakevendor.example/Billing/v1", "https://fakevendor.example:8443/billing/v1", "http://fakevendor.example/billing/v1",
		"https://fakevendor.example/billing/v1?x=1", "https://fakevendor.example.evil/billing/v1", "https://fakevendor.example/billing"} {
		if sameServer(a, other) || serverKey(other) == serverKey(a) {
			t.Fatalf("%s: the same key", other)
		}
	}
	for _, none := range []string{"", "fakevendor.example/billing/v1", "https://user@fakevendor.example/billing/v1", "::"} {
		if k := serverKey(none); k != "" {
			t.Fatalf("%q: key %s", none, k)
		}
	}
	// The key is the SHA-256 of the normalized form, so it can be made on any
	// machine: printf %s 'https://fakevendor.example/billing/v1' | shasum -a 256
	if serverKey(a) != "13552d6e2549e0eeb776e9ae6dbd97661e952be2a347c850e85fb0e12e32799b" {
		t.Fatalf("serverKey(%s) = %s", a, serverKey(a))
	}
}
