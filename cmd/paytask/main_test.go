package main

import "testing"

// The task fills only at an exact listed host: a subdomain, a URL or a bare
// word isn't one.
func TestExactHosts(t *testing.T) {
	h := exactHosts(" Shop-ABC.lambda-url.eu-west-1.on.aws , https://x.example/pay, localhost, a.b:443,, ")
	if !h["shop-abc.lambda-url.eu-west-1.on.aws"] {
		t.Fatalf("the listed host is missing: %v", h)
	}
	for _, never := range []string{"sub.shop-abc.lambda-url.eu-west-1.on.aws", "https://x.example/pay", "x.example", "localhost", "a.b:443", "a.b"} {
		if h[never] {
			t.Errorf("%q counts as a listed shop", never)
		}
	}
	if len(exactHosts("")) != 0 {
		t.Error("an empty list isn't empty")
	}
}
