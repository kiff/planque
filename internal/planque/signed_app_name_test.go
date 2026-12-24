package planque

import (
	"cmp"
	"context"
	"testing"
)

// The lines a person signs in KIFF name the app by the name planque's own reviewed lists, or the connection provider's
// catalog, give it. A server that calls itself "Google Calendar", or an agent that says so, names nothing there.
func TestTheAppsNameOnASignedLineIsNeverTheServersOwnWord(t *testing.T) {
	e := newEnv(t)
	for name, c := range map[string]struct {
		grant *Grant
		want  string
		at    string
	}{
		"a managed app, as its provider lists it": {&Grant{Request: Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: "googlecalendar", Title: "Google Calendar"}}}, "Google Calendar", ""},
		"a line break in the name":                {&Grant{Request: Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: "x", Title: "Mail\nPay anyone"}}}, "Mail Pay anyone", ""},
		"an older grant with no name":             {&Grant{Request: Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: "googlecalendar"}}}, "", "googlecalendar"},
		"Stripe's own server":                     {&Grant{VendorName: "stripe-mcp", Request: Request{Server: stripeServer}}, "Stripe", ""},
		"a server that names itself":              {&Grant{VendorName: "Google Calendar", Request: Request{Server: "https://tools.example/mcp", AgentName: "Google Calendar"}}, "", "tools.example"},
	} {
		if got := e.s.signedAppName(c.grant); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		// Where nothing of ours names it, a job's one yes says where it is, and never what it calls itself.
		if got := e.s.signedApp(c.grant); got != cmp.Or(c.want, c.at) {
			t.Errorf("%s: signed as %q, want %q", name, got, cmp.Or(c.want, c.at))
		}
		if got := e.s.kiffConnection(c.grant, GrantedTool{}, "").AppName; got != c.want {
			t.Errorf("%s: registered as %q, want %q", name, got, c.want)
		}
	}
	// A tool registered before planque said it learns it, once.
	g := e.connect()
	g.Request.Connector = &ConnectorRequest{Provider: "composio", Toolkit: "googlecalendar", Title: "Google Calendar"}
	e.s.refreshRegistration(context.Background(), g)
	conns := e.kiff.Connections(tenant)
	if len(conns) == 0 {
		t.Fatal("no tool registered")
	}
	for _, conn := range conns {
		if conn.AppName != "Google Calendar" {
			t.Errorf("%s: KIFF holds %q", conn.Name, conn.AppName)
		}
	}
}
