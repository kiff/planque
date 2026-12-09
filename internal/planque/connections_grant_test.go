package planque

import (
	"fmt"
	"testing"

	"github.com/kiff/planque/internal/kiff"
)

// Settings → Buying picks the app the shop's documents go to by its grant id,
// read from the account's connections. Any key of the account reads a grant's
// view by its id, so the ids go only to a person, with their own session, who
// manages billing: never a taf's key, Setup's, an API key, a view-only Chrome,
// a device session KIFF names no platform for, or a person who doesn't manage
// billing.
func TestOnlyWhoeverManagesBillingReadsTheConnectionsGrantIDs(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	billing := []string{"read", "billing.manage"}
	e.kiff.Keys["s_billing"] = kiff.Me{TenantID: tenant, Capabilities: billing}
	e.kiff.Keys["s_cards"] = kiff.Me{TenantID: tenant, Capabilities: []string{"read", "cards.manage"}}
	e.kiff.Keys["s_agent_billing"] = kiff.Me{TenantID: tenant, AgentID: "agt_taf", Capabilities: billing}
	e.kiff.Keys["k_api_billing"] = kiff.Me{TenantID: tenant, APIKey: true, Capabilities: billing}
	e.kiff.Keys["s_chrome_billing"] = kiff.Me{TenantID: tenant, DeviceSession: true, DevicePlatform: "chrome", Capabilities: billing}
	e.kiff.Keys["s_device_unnamed_billing"] = kiff.Me{TenantID: tenant, DeviceSession: true, Capabilities: billing}
	e.kiff.Keys["s_other_billing"] = kiff.Me{TenantID: "tnt_other", Capabilities: billing}

	listed := func(key string) (int, map[string]any) {
		t.Helper()
		st, out := e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, key)
		if st != 200 {
			return st, nil
		}
		list, _ := out["connections"].([]any)
		if len(list) != 1 {
			t.Fatalf("%s: want the one connection: %v", key, out)
		}
		return st, list[0].(map[string]any)
	}

	if _, c := listed("s_billing"); c["grant"] != g.ID {
		t.Fatalf("whoever manages billing: grant %v, want %s", c["grant"], g.ID)
	}
	for _, key := range []string{"k_setup", "s_cards", "s_agent_billing", "k_api_billing", "s_chrome_billing", "s_device_unnamed_billing"} {
		st, c := listed(key)
		if st != 200 {
			t.Fatalf("%s: %d, want the list without ids", key, st)
		}
		if _, ok := c["grant"]; ok {
			t.Fatalf("%s reads the grant id: %v", key, c)
		}
		// Everything else is as before.
		if c["agent"] != g.Request.Agent || c["kind"] != KindProvider {
			t.Fatalf("%s: %v", key, c)
		}
	}
	if st, _ := listed("s_other_billing"); st != 403 {
		t.Fatalf("another account's billing session: %d, want 403", st)
	}
}

// The rule itself: a person's own session holding billing.manage, from any
// device KIFF names but the view-only Chrome.
func TestSeesGrantIDsIsAPersonsOwnBillingSession(t *testing.T) {
	cases := []struct {
		me   kiff.Me
		want bool
	}{
		{kiff.Me{Capabilities: []string{"billing.manage"}}, true},
		{kiff.Me{DeviceSession: true, DevicePlatform: "ios", Capabilities: []string{"billing.manage"}}, true},
		{kiff.Me{Capabilities: []string{"cards.manage", "members.manage"}}, false},
		{kiff.Me{APIKey: true, Capabilities: []string{"billing.manage"}}, false},
		{kiff.Me{AgentID: "agt", Capabilities: []string{"billing.manage"}}, false},
		{kiff.Me{DeviceSession: true, DevicePlatform: "chrome", Capabilities: []string{"billing.manage"}}, false},
		// A device session KIFF names no platform for (its record unread, or a legacy phone) could be the Chrome: closed.
		{kiff.Me{DeviceSession: true, Capabilities: []string{"billing.manage"}}, false},
		{kiff.Me{DeviceSession: true, DevicePlatform: "android", Capabilities: []string{"billing.manage"}}, true},
		// Chrome named on a session KIFF doesn't mark as a device's: still never.
		{kiff.Me{DevicePlatform: "chrome", Capabilities: []string{"billing.manage"}}, false},
	}
	for i, c := range cases {
		if got := seesGrantIDs(c.me); got != c.want {
			t.Errorf("case %d %+v: %v, want %v", i, c.me, got, c.want)
		}
	}
}

// The Chromes' ids: a person's own session, from any device, the account's
// own Chrome included; never a key, nor a key or session bound to an agent.
func TestSeesChromeIDsIsAPersonsOwnSession(t *testing.T) {
	cases := []struct {
		me   kiff.Me
		want bool
	}{
		{kiff.Me{}, true},
		{kiff.Me{DeviceSession: true, DevicePlatform: "ios"}, true},
		{kiff.Me{DeviceSession: true, DevicePlatform: "chrome"}, true},
		{kiff.Me{DeviceSession: true}, true},
		{kiff.Me{APIKey: true}, false},
		{kiff.Me{AgentID: "agt"}, false},
		{kiff.Me{APIKey: true, AgentID: "agt_setup"}, false},
		{kiff.Me{DeviceSession: true, DevicePlatform: "chrome", AgentID: "agt"}, false},
	}
	for i, c := range cases {
		if got := seesChromeIDs(c.me); got != c.want {
			t.Errorf("case %d %+v: %v, want %v", i, c.me, got, c.want)
		}
	}
}

// A key bound to an agent reads a grant, and lists a connection, only when
// the grant is its own agent's, or it's the account's Setup; another agent's
// key is told no such grant. A person's
// session reads both as before.
func TestAnAgentKeyReadsOnlyItsOwnAgentsGrants(t *testing.T) {
	e, f := newConnectorFixture(t)
	g := connectConnector(t, e, f)
	e.kiff.Keys["s_other_agent"] = kiff.Me{TenantID: tenant, AgentID: "agt_other", Capabilities: []string{"read"}}
	e.kiff.Keys["s_own_agent"] = kiff.Me{TenantID: tenant, AgentID: g.Request.Agent, Capabilities: []string{"read"}}
	e.kiff.Keys["s_person"] = kiff.Me{TenantID: tenant, Capabilities: []string{"read"}}
	path := "/v1/accounts/" + tenant + "/grants/" + g.ID
	for key, want := range map[string]int{"s_other_agent": 404, "s_own_agent": 200, "k_setup": 200, "s_person": 200} {
		if st, out := e.do("GET", path, nil, nil, key); st != want {
			t.Fatalf("%s reads the grant: %d, want %d (%v)", key, st, want, out)
		}
	}
	// Another taf's answer for a real grant is the answer for none.
	_, real := e.do("GET", path, nil, nil, "s_other_agent")
	_, none := e.do("GET", "/v1/accounts/"+tenant+"/grants/grt_none", nil, nil, "s_other_agent")
	if fmt.Sprint(real) != fmt.Sprint(none) {
		t.Fatalf("another taf tells a real grant from none: %v, %v", real, none)
	}
	for key, want := range map[string]int{"s_other_agent": 0, "s_own_agent": 1, "k_setup": 1, "s_person": 1} {
		st, out := e.do("GET", "/v1/accounts/"+tenant+"/connections", nil, nil, key)
		if list, _ := out["connections"].([]any); st != 200 || len(list) != want {
			t.Fatalf("%s lists %v (%d), want %d", key, out["connections"], st, want)
		}
	}
}
