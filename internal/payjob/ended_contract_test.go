package payjob

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// payEndedSHA256 is the vendored contract's hash: a copy edited here, not taken again from KIFF, fails.
const payEndedSHA256 = "30a05089433f4da9635fa06590946cf6053892114d3b310ed88afdc971e2abf6"

// Ended is KIFF's list of steps, name for name: kiff/cloud contract/testdata/pay-ended.json, vendored byte for byte
// (kiff/tafs contracts/pay-ended.json is the same file). Every hop keeps a step on it and drops any other value, so a
// step added on one side and not the other would be dropped on its way to the owner, whatever the count.
func TestEndedIsKIFFsListOfSteps(t *testing.T) {
	raw, err := os.ReadFile("testdata/pay-ended.json")
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != payEndedSHA256 {
		t.Fatalf("testdata/pay-ended.json isn't the vendored copy (sha256 %x): take it again from KIFF and update the hash", sum)
	}
	var c struct {
		Steps   []string `json:"steps"`
		Dropped []string `json:"dropped"`
	}
	if err := json.Unmarshal(raw, &c); err != nil || len(c.Steps) == 0 || len(c.Dropped) == 0 {
		t.Fatalf("the contract: %v, %d steps, %d dropped", err, len(c.Steps), len(c.Dropped))
	}
	want := map[string]bool{}
	for _, s := range c.Steps {
		if want[s] {
			t.Errorf("%q is listed twice", s)
		}
		want[s] = true
	}
	for s := range Ended {
		if !want[s] {
			t.Errorf("Ended has %q, which KIFF's list hasn't: KIFF would drop it", s)
		}
	}
	for s := range want {
		if !Ended[s] {
			t.Errorf("KIFF's list has %q, which Ended hasn't: planque would drop it", s)
		}
	}
	for _, d := range c.Dropped {
		if Ended[d] {
			t.Errorf("%q is dropped by every hop, but Ended keeps it", d)
		}
	}
}
