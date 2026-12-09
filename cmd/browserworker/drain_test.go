package main

import (
	"testing"
	"time"
)

// The drain is whole seconds from 0 to 100, 15 unset: anything else stops
// the worker from starting, as it couldn't keep within its stopTimeout.
func TestTheDrainIsReadFromItsSetting(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 15 * time.Second, "0": 0, "95": 95 * time.Second, "100": 100 * time.Second} {
		if d, err := drainFor(v); err != nil || d != want {
			t.Errorf("%q: %v %v, want %v", v, d, err, want)
		}
	}
	for _, v := range []string{"101", "-1", "1m", "9.5", " 5"} {
		if _, err := drainFor(v); err == nil {
			t.Errorf("%q was taken", v)
		}
	}
}
