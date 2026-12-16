package main

import (
	"strings"
	"testing"
)

// planque's client to the browser worker: an https URL needs the worker's
// pin (one, or two through a rotation). Plain http is refused, with a pin or
// without: the worker has been reached by TLS since 9 Dec, and over http
// typed text, pages and sign-ins would cross the network readable.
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
		{"http", "", false},
		{"http", pin, false},
	} {
		hc, err := workerHTTP(c.scheme, c.pins)
		if (err == nil) != c.ok || (c.ok && hc == nil) {
			t.Errorf("%s with %q: %v", c.scheme, c.pins, err)
		}
	}
}

// At start, planque refuses a browser worker it would reach over plain http,
// and says why, before anything is offered. An https worker with its key
// starts.
func TestAPlainHTTPWorkerIsRefusedAtStart(t *testing.T) {
	for _, c := range []struct {
		raw, key string
		ok       bool
	}{
		{"https://worker.internal:8787", "k", true},
		{"http://worker.internal:8787", "k", false},
		{"HTTP://worker.internal:8787", "k", false},
		{"https://worker.internal:8787", "", false},
		{"ftp://worker.internal", "k", false},
		{"https://user@worker.internal", "k", false},
	} {
		_, err := workerURL(c.raw, c.key)
		if (err == nil) != c.ok {
			t.Errorf("%q with key %q: %v, want ok %v", c.raw, c.key, err, c.ok)
		}
	}
	if _, err := workerURL("http://worker.internal:8787", "k"); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("an http worker's refusal should say it needs https: %v", err)
	}
}
