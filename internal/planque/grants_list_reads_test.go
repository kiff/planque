package planque

import (
	"testing"
)

// The owner's list of grants reads the account's grant records once: what
// it costs grows by one record read for each grant the account has finished
// with, never by two. The account lookup before it reads only the grants
// that still count. The Eval account's list took 17 to 22 s (15 Dec) after
// three weeks of finished grants, read twice by each list.
// Category: reliability
// Attack: an account that ran many connections read every finished grant twice on each list, until the app's read timed out
// Refused: the lookup reads only live grants, and the list's one read is the only read of finished ones
// Plant: lookUpAccounts querying GRANT# again.
func TestTheOwnersListReadsFinishedGrantsOnce(t *testing.T) {
	read := func(finished int) int {
		e, f := newConnectorFixture(t)
		connectConnector(t, e, f)
		kv := &countingKV{KV: e.s.KV}
		e.s.KV = kv
		finishedGrants(t, e.s, finished)
		readGrants(t, e, 0)
		kv.read = 0
		readGrants(t, e, 0)
		return kv.read
	}
	few, many := read(5), read(200)
	if many-few != 195 {
		t.Fatalf("a list read %d items at 5 finished grants and %d at 200: %d more, want 195 (one each)", few, many, many-few)
	}
}
