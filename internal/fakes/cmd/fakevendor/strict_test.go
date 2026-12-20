package main

import "testing"

// A deployed fake refuses a charge it doesn't hold unless its setting turns that off by name: unset, "on", or a
// misspelling all stay strict.
func TestADeployedFakeIsStrictUnlessTurnedOff(t *testing.T) {
	for setting, want := range map[string]bool{"": true, "on": true, "Off": true, "of": true, "off": false} {
		if got := strictCharges(setting); got != want {
			t.Errorf("FAKEVENDOR_STRICT_CHARGES=%q: strict %v, want %v", setting, got, want)
		}
	}
}
