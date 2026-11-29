package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

func TestCheckNetwork(t *testing.T) {
	ok := checkNet{
		Lookup: func(_ context.Context, h string) ([]string, error) {
			if h == "shop.example" || h == "api.stripe.com" {
				return []string{"203.0.113.1"}, nil
			}
			return nil, errors.New("NXDOMAIN")
		},
		Dial:    func(context.Context, string) (net.Conn, error) { return nil, errors.New("timeout") },
		Connect: func(context.Context, string, string) (int, error) { return 403, nil },
	}
	if f := checkNetwork(context.Background(), ok, []string{"shop.example", "api.stripe.com"}, "proxy:3128"); len(f) != 0 {
		t.Fatalf("a network that holds: %v", f)
	}
	leaky := ok
	leaky.Lookup = func(context.Context, string) ([]string, error) { return []string{"203.0.113.1"}, nil }
	leaky.Dial = func(context.Context, string) (net.Conn, error) { a, b := net.Pipe(); b.Close(); return a, nil }
	leaky.Connect = func(context.Context, string, string) (int, error) { return 200, nil }
	f := checkNetwork(context.Background(), leaky, []string{"shop.example"}, "proxy:3128")
	all := strings.Join(f, "\n")
	for _, want := range []string{"example.com", "reached 1.1.1.1:443", "the proxy didn't refuse"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in %v", want, f)
		}
	}
	missing := ok
	missing.Lookup = func(context.Context, string) ([]string, error) { return nil, errors.New("NXDOMAIN") }
	if f := checkNetwork(context.Background(), missing, []string{"shop.example"}, "proxy:3128"); len(f) != 1 || !strings.Contains(f[0], "shop.example") {
		t.Errorf("a needed name blocked: %v", f)
	}
}
