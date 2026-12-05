package planque

import (
	"sync/atomic"
	"testing"
)

// A managed connection never says it's unproved, whatever proof is or isn't
// recorded for its app: keeping the provider's connections working is the
// provider's job, not a run of ours.
func TestAManagedGrantNeverSaysUnproved(t *testing.T) {
	e, _ := gated(t, []string{"Desk Demo"}, nil)
	for _, proved := range []map[string]Proof{
		{},
		{"deskdemo": {At: "2026-11-20", How: "oauth", Route: "own"}},
		{"deskdemo": {At: "2026-11-20", How: "key"}},
	} {
		e.s.Proved = proved
		st, out := askManaged(e)
		if st != 201 {
			t.Fatalf("ask: %d %v", st, out)
		}
		if u, there := out["grant"].(map[string]any)["unproved"]; there {
			t.Errorf("proofs %v: the managed grant says unproved %v", proved, u)
		}
	}
}

// A green monitor run of our own client's entry for an app (googlesheets@1)
// proves that entry, not the managed route to the same app.
func TestAnOwnClientGreenProvesOnlyItsOwnEntry(t *testing.T) {
	var calls atomic.Int32
	srv := kiffState(t, map[string]string{"googlesheets@1": "green"}, &calls)
	defer srv.Close()
	e, _ := gated(t, []string{"Google Sheets"}, nil)
	e.s.CatalogEntries = map[string]CatalogEntry{"googlesheets@1": {Vendor: "Google Sheets", Application: "googlesheets"}}
	e.s.ProofState = NewProofState(srv.URL+"/v1/ops/proofs/state", "state-token")
	proved := e.s.provedMap(t.Context())
	if proofOf(proved, "googlesheets@1", "oauth") == nil {
		t.Fatalf("the own client's entry isn't proved by its green run: %+v", proved)
	}
	if proofOf(proved, "connector:composio:googlesheets", "oauth") != nil {
		t.Fatalf("the own client's green run proves the managed route: %+v", proved)
	}
}
