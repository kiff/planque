package main

import "testing"

func TestPayHost(t *testing.T) {
	if h, err := payHost("https://ABC.lambda-url.eu-west-1.on.aws/"); err != nil || h != "abc.lambda-url.eu-west-1.on.aws" {
		t.Errorf("%q %v", h, err)
	}
	for _, bad := range []string{"", "http://a.example", "https://a.example:8443", "https://u@a.example", "https://a.example/x", "https://a.example?q=1"} {
		if _, err := payHost(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
