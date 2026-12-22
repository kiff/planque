package permit

import "testing"

// KIFF's own cases of what a permit says of its call (kiff/cloud contract/testdata/permits.json).
func TestWhetherACallOnlyLookedIsWhatKIFFSigned(t *testing.T) {
	for _, c := range []struct{ id, class, approval, look string }{
		{"a look that ran unasked", "read", "", "yes"},
		{"a look its person was asked about and allowed", "read", "exc_1", "no"},
		{"a look that hands out access, which always asks", "irreversible", "exc_2", "no"},
		{"a write", "write", "", "no"},
		{"a payment", "money", "exc_3", "no"},
		{"a permit from before the class was signed", "", "", "unknown"},
		{"a class nobody named", "peek", "", "unknown"},
	} {
		look, told := Permit{Class: c.class, Approval: c.approval}.Look()
		got := map[bool]string{true: "yes", false: "no"}[look]
		if !told {
			got = "unknown"
		}
		if got != c.look {
			t.Errorf("%s: %s, want %s", c.id, got, c.look)
		}
	}
}
