package planque

import (
	"strings"
	"testing"
)

// kiff/agents#139: read-only is the vendor's word. The asking agent can't
// grant a vendor write as a read: not when it sets a listed grant's tools,
// and not when it asks for known tools. Each of the test vendor's writes
// moves money, so one asked for by name is held at the request (the money
// floor, money_floor.go), before any sign-in and before anything reaches
// KIFF; a write that moves no money fails closed at connect.
func TestReadOnlyIsTheVendorsWord(t *testing.T) {
	e := newEnv(t)
	id := e.listedGrant()
	at := "/v1/accounts/" + tenant + "/grants/" + id + "/tools"
	st, out := e.do("POST", at, map[string]any{"tools": []any{map[string]any{"tool": "payout_balance", "title": "Payout balance", "read_only": true}}}, nil, "k_setup")
	if st != 400 || !strings.Contains(out["error"].(string), "isn't read-only") {
		t.Fatalf("a vendor write asked for as a read: %d %v", st, out)
	}
	if st, out := e.do("POST", at, map[string]any{"tools": []any{map[string]any{"tool": "list_charges", "title": "List charges", "read_only": true}}}, nil, "k_setup"); st != 200 ||
		!strings.Contains(out["text"].(string), "reads only") {
		t.Fatalf("a vendor read: %d %v", st, out)
	}

	// Known tools, no catalog yet: a write that moves money is held at once,
	// whatever the agent says of it.
	e2 := newEnv(t)
	e2.enrol()
	st, out = e2.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e2.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{map[string]any{"tool": "payout_balance", "title": "Payout balance", "read_only": true}}}, nil, "k_setup")
	if st != 400 || out["code"] != refToolNotServed || out["tool"] != "payout_balance" {
		t.Fatalf("request: %d %v", st, out)
	}
	if _, ok := e2.kiff.Connection(tenant, "payout_balance"); ok {
		t.Fatal("KIFF has the write registered as a read")
	}
	if a, r := e2.vendor.Live(); a != 0 || r != 0 {
		t.Fatalf("a sign-in was started: %d, %d", a, r)
	}
}
