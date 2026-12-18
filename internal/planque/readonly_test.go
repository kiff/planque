package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/kiff"
)

// kiff/agents#139: read-only is the vendor's word. The asking agent can't
// grant a vendor write as a read: not when it sets a listed grant's tools,
// and not when it asks for known tools, which fail closed at connect,
// before anything reaches KIFF.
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

	// Known tools, no catalog yet: checked against the vendor's list at connect.
	e2 := newEnv(t)
	e2.enrol()
	st, out = e2.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e2.vendor.MCPURL(), "agent": "agt_taf",
		"tools": []any{map[string]any{"tool": "payout_balance", "title": "Payout balance", "read_only": true}}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	if st, out := e2.approveAndSignIn(out["id"].(string), out["digest"].(string)); st == 200 && out["status"] == StatusConnected {
		t.Fatalf("a vendor write connected as a read: %d %v", st, out)
	}
	if _, ok := e2.kiff.Connection(tenant, "payout_balance"); ok {
		t.Fatal("KIFF has the write registered as a read")
	}
	if a, r := e2.vendor.Live(); a != 0 || r != 0 {
		t.Fatalf("the sign-in wasn't revoked: %d, %d", a, r)
	}
}

// A money lookup (read-only at the vendor, money in KIFF's tables, such as a
// list of charges) asked as a setup read is refused for what it is, with what
// to send instead: the taf's own tool, without setup_reads. Never "the vendor
// doesn't mark it so", which the vendor does, and which no request can fix
// (Setup Eval 50221599093: Setup dropped the charge list).
func TestAMoneyLookupAskedAsASetupReadSaysAskItAsTheTafsOwn(t *testing.T) {
	e := newEnv(t)
	e.kiff.Classes = map[string]kiff.ToolClass{"list_charges": {Class: "money", Floor: "money"}}
	id := e.listedGrant()
	at := "/v1/accounts/" + tenant + "/grants/" + id + "/tools"
	refund := map[string]any{"tool": "create_refund", "title": "Refund a charge"}
	st, out := e.do("POST", at, map[string]any{"tools": []any{map[string]any{"tool": "list_charges", "title": "List charges",
		"read_only": true, "setup_reads": true}, refund}}, nil, "k_setup")
	msg, _ := out["error"].(string)
	if st != 400 || !strings.Contains(msg, "money lookup") || !strings.Contains(msg, "without setup_reads") ||
		strings.Contains(msg, "doesn't mark it so") {
		t.Fatalf("a money lookup asked as a setup read: %d %v", st, out)
	}
	if st, out := e.do("POST", at, map[string]any{"tools": []any{map[string]any{"tool": "list_charges", "title": "List charges",
		"read_only": true}}}, nil, "k_setup"); st != 200 {
		t.Fatalf("the same lookup asked as the taf's own: %d %v", st, out)
	}
}
