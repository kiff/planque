package main

import (
	"strings"
	"testing"
)

// planque's client to the browser worker: an https URL needs the worker's
// pin (one, or two through a rotation), and a pin with an http URL is
// refused, since it would check nothing. Plain http still starts while the
// worker rolls to TLS.
func TestTheWorkersURLAndPin(t *testing.T) {
	pin := strings.Repeat("ab", 32)
	other := strings.Repeat("cd", 32)
	for _, c := range []struct {
		scheme, pins string
		ok           bool
	}{
		{"https", pin, true},
		{"https", pin + "," + other, true},
		{"https", " " + strings.ToUpper(pin) + " ", true},
		{"https", "", false},
		{"https", pin + "," + other + "," + pin, false},
		{"https", "not-a-pin", false},
		{"http", "", true},
		{"http", pin, false},
	} {
		hc, err := workerHTTP(c.scheme, c.pins)
		if (err == nil) != c.ok || (c.ok && hc == nil) {
			t.Errorf("%s with %q: %v", c.scheme, c.pins, err)
		}
	}
}
