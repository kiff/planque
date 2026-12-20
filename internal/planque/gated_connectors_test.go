package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/connector/evalconnect"
	"github.com/kiff/planque/internal/fakes"
)

// gateTo makes composio, in these fixtures, a gated connector open only to
// tenants: what the Eval's switch does for its own connector.
func gateTo(e *env, tenants ...string) {
	named := map[string]bool{}
	for _, t := range tenants {
		named[t] = true
	}
	e.s.GatedConnectors = map[string]map[string]bool{"composio": named}
}

// The Eval's connector is gated whatever the map says, and a gated connector
// is never the one a read that names none picks.
func TestTheEvalConnectorIsGatedAndNeverADefault(t *testing.T) {
	s := &Server{Connectors: map[string]connector.Provider{"composio": fakeCatalogProvider{}, evalconnect.ProviderID: fakeCatalogProvider{}}}
	if s.connectorFor(evalconnect.ProviderID, tenant) != nil || s.connectorOpenTo(evalconnect.ProviderID, "") {
		t.Fatal("registered without its tenants, the Eval's connector was open")
	}
	if !slices.Equal(s.openProviderIDs(), []string{"composio"}) || s.connectorFor("composio", tenant) == nil {
		t.Fatalf("open: %v", s.openProviderIDs())
	}
	s.GatedConnectors = map[string]map[string]bool{evalconnect.ProviderID: {"eval_a": true}}
	if s.connectorFor(evalconnect.ProviderID, "eval_a") == nil {
		t.Fatal("closed to its own tenant")
	}
	for _, other := range []string{tenant, "", "eval_b", "EVAL_A"} {
		if s.connectorFor(evalconnect.ProviderID, other) != nil {
			t.Fatalf("open to %q", other)
		}
	}
	if !slices.Equal(s.openProviderIDs(), []string{"composio"}) {
		t.Fatalf("a gated connector is a default: %v", s.openProviderIDs())
	}
}

// Closed to the tenant, the connector isn't in its catalog, and no
// connection to it is asked for.
func TestAGatedConnectorIsNotInAnotherTenantsCatalogOrAsks(t *testing.T) {
	e, f := newConnectorFixture(t)
	gateTo(e, "eval_other")
	path := "/v1/accounts/" + tenant + "/catalog"
	st, out := e.do("GET", path, nil, nil, "k_setup")
	if st == 200 && (out["provider"] == "composio" || len(entriesFrom(out, "connector:composio:")) != 0) {
		t.Fatalf("catalog: %d %v", st, out)
	}
	if st, out := e.do("GET", path+"?provider=composio", nil, nil, "k_setup"); st == 200 && len(entriesFrom(out, "connector:composio:")) != 0 {
		t.Fatalf("catalog named: %d %v", st, out)
	}
	if st, out := e.do("GET", path+"/tools?q=reply", nil, nil, "k_setup"); st == 200 && strings.Contains(mustJSONString(out), "composio") {
		t.Fatalf("search: %d %v", st, out)
	}
	ask := map[string]any{"agent": "agt_taf", "new_sign_in": true}
	if st, out := e.do("POST", path+"/connector:composio:desk_demo/grants", ask, nil, "k_setup"); st < 400 || f.authorizations != 0 {
		t.Fatalf("ask: %d %v, %d sign-ins", st, out, f.authorizations)
	}
	// Named for the tenant, all of it is there.
	gateTo(e, "eval_other", tenant)
	if st, out := e.do("GET", path+"?provider=composio", nil, nil, "k_setup"); st != 200 || len(entriesFrom(out, "connector:composio:")) == 0 {
		t.Fatalf("catalog when open: %d %v", st, out)
	}
	requestConnector(t, e)
}

func entriesFrom(out map[string]any, prefix string) []string {
	var ids []string
	list, _ := out["entries"].([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		for _, k := range []string{"id", "entry"} {
			if id, _ := m[k].(string); strings.HasPrefix(id, prefix) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// A connection made while open is cut off the moment the connector closes to
// its tenant: a call, even with its permit, sends nothing.
func TestAGatedConnectorsCallsStopWhenItClosesToTheTenant(t *testing.T) {
	e, f := newConnectorFixture(t)
	gateTo(e, tenant)
	g := connectConnector(t, e, f)
	ctx := context.Background()
	args := json.RawMessage(`{"ticket":"ticket_demo","text":"hello","planque_op":"operation_demo"}`)
	mint := func(op string) string {
		return e.kiff.Mint(fakes.Permit{Audience: g.Audience, Tenant: tenant, Tool: "reply_ticket", Sub: "agt_taf", Op: op, Args: json.RawMessage(strings.Replace(string(args), "operation_demo", op, 1))})
	}
	gateTo(e, "eval_other")
	closed := json.RawMessage(strings.Replace(string(args), "operation_demo", "operation_closed", 1))
	if res := mustJSONString(e.s.call(ctx, g, "reply_ticket", closed, mint("operation_closed"))); f.executions != 0 || strings.Contains(res, "reply_demo") {
		t.Fatalf("closed: %s, %d sent", res, f.executions)
	}
	gateTo(e, tenant)
	if res := mustJSONString(e.s.call(ctx, g, "reply_ticket", args, mint("operation_demo"))); f.executions != 1 || !strings.Contains(res, "reply_demo") {
		t.Fatalf("open: %s, %d sent", res, f.executions)
	}
}

// An event for a tenant the connector isn't open to is dropped and logged,
// never matched to a call; open again, the same event goes through.
func TestAGatedConnectorsEventForAnotherTenantIsDroppedAndLogged(t *testing.T) {
	e, f, g := newEventFixture(t)
	f.enable(t, g)
	var logged bytes.Buffer
	e.s.Logger = slog.New(slog.NewTextHandler(&logged, nil))
	gateTo(e, "eval_other")
	if st := f.event(t, nil, false); st != 202 || f.sends != 0 {
		t.Fatalf("closed: %d, %d sent", st, f.sends)
	}
	if !strings.Contains(logged.String(), "event dropped") || !strings.Contains(logged.String(), "trigger_events") {
		t.Fatalf("not logged: %q", logged.String())
	}
	if deliveries, _ := e.kv.Query(context.Background(), deliveryPK, ""); len(deliveries) != 0 {
		t.Fatalf("a dropped event was kept: %d", len(deliveries))
	}
	gateTo(e, tenant)
	if st := f.event(t, nil, false); st != 202 || f.sends != 1 {
		t.Fatalf("open: %d, %d sent", st, f.sends)
	}
}

// An event queued while open is dropped, not sent, once the connector closes
// to its tenant.
func TestAQueuedEventIsDroppedWhenItsConnectorClosesToTheTenant(t *testing.T) {
	e, f, g := newEventFixture(t)
	f.enable(t, g)
	gateTo(e, tenant)
	f.status = 503
	if st := f.event(t, nil, false); st != 503 || f.sends != 1 {
		t.Fatal("delivery was not queued")
	}
	id := f.message.ID
	gateTo(e, "eval_other")
	f.now = f.now.Add(61 * time.Second)
	f.status = 202
	if _, err := e.s.deliverEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.sends != 1 {
		t.Fatal("a closed connector's queued event was sent")
	}
	var record eventDelivery
	if _, err := getDoc(context.Background(), e.kv, deliveryPK, id, &record); err != nil || record.State != "dropped" || len(record.Sealed) != 0 {
		t.Fatalf("not dropped: %v %+v", err, record.State)
	}
}

// A read that names no provider takes the open one whenever there is one, the
// Eval's connector included for its own tenant; only on a planque with no open
// provider (a test stack) does the gated one become that tenant's default,
// and never another tenant's.
func TestAGatedConnectorIsADefaultOnlyWhereNothingIsOpen(t *testing.T) {
	gated := map[string]map[string]bool{evalconnect.ProviderID: {"eval_a": true}}
	s := &Server{Connectors: map[string]connector.Provider{"composio": fakeCatalogProvider{}, evalconnect.ProviderID: fakeCatalogProvider{}}, GatedConnectors: gated}
	for _, tn := range []string{"eval_a", tenant, ""} {
		if got := s.defaultProvider(tn); got != "composio" {
			t.Fatalf("with an open provider, %q's default is %q", tn, got)
		}
	}
	s = &Server{Connectors: map[string]connector.Provider{evalconnect.ProviderID: fakeCatalogProvider{}}, GatedConnectors: gated}
	if got := s.defaultProvider("eval_a"); got != evalconnect.ProviderID {
		t.Fatalf("its own tenant's default is %q", got)
	}
	for _, other := range []string{tenant, "", "eval_b", "EVAL_A"} {
		if got := s.defaultProvider(other); got != "" {
			t.Fatalf("%q got the gated connector as a default: %q", other, got)
		}
	}
	if len(s.openProviderIDs()) != 0 {
		t.Fatalf("a gated connector is open: %v", s.openProviderIDs())
	}
}
