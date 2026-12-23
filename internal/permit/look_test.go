package permit

import "testing"

// KIFF's own cases of what a permit says its call does (kiff/cloud contract/testdata/permits.json).
func TestWhetherACallOnlyLookedIsWhatKIFFSigned(t *testing.T) {
	for _, c := range []struct {
		id, does string
		looks    bool
	}{
		{"a look, whether or not its person was asked", "look", true},
		{"a change, whether or not its person was asked", "change", false},
		{"a change that reached nobody, run without asking", "plain", true},
		{"a permit that doesn't say", "", true},
		{"a word nobody named", "peek", true},
	} {
		if got := (Permit{Does: c.does}).Looks(); got != c.looks {
			t.Errorf("%s: %v, want %v", c.id, got, c.looks)
		}
	}
}
