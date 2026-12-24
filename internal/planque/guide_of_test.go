package planque

import "testing"

// Every connection says which guide is its app's, however its person connected it: a managed app, the vendor's own sign-in, and
// a key of theirs, which had none, so that Coach asked how customers pay before it had read what can be done.
func TestAConnectionSaysItsAppsGuide(t *testing.T) {
	e, v := stripeShop(t)
	st, out := e.askAPIGrant(v, deposit(nil), nil)
	if st != 201 {
		t.Fatalf("asked: %d %v", st, out)
	}
	if st, out := e.giveKey(out["id"].(string), out["digest"].(string), v.key); st != 200 {
		t.Fatalf("its key: %d %v", st, out)
	}
	was := guideFor
	t.Cleanup(func() { guideFor = was })
	guideFor = func(host string) string { return map[string]string{"127.0.0.1": "stripe"}[host] }
	st, rows := e.connections("k_setup")
	if st != 200 || len(rows) != 1 || rows[0]["guide"] != "stripe" {
		t.Fatalf("a key's: %d %v", st, rows)
	}
	e.s.ServerApps = map[string]string{stripeServer: StripeEntry}
	for name, c := range map[string]struct {
		g    Request
		want string
	}{
		"a managed app":               {Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: "gmail"}}, "gmail"},
		"the vendor's own sign-in":    {Request{Server: stripeServer}, "stripe"},
		"a server with no guide":      {Request{Server: "https://mcp.example.com"}, ""},
		"a managed app with no guide": {Request{Connector: &ConnectorRequest{Provider: "composio", Toolkit: "nobodys_app"}}, ""},
		"a key to an API with none":   {Request{API: &APIRequest{Base: "https://api.example.com/v1"}}, ""},
	} {
		if got := e.s.guideOf(&Grant{Request: c.g}); got != c.want {
			t.Errorf("%s: %q; want %q", name, got, c.want)
		}
	}
	// What it says is what the guide's own route takes.
	if st, out := e.do("GET", "/v1/accounts/"+tenant+"/catalog/stripe/guide", nil, nil, "k_setup"); st != 200 || out["app"] != "stripe" {
		t.Errorf("its route: %d %v", st, out["app"])
	}
}
