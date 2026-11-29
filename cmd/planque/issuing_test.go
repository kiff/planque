package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Issuing is off unless asked for, test mode only, and never on with a key
// it can't read or a live one.
func TestIssuingFrom(t *testing.T) {
	key := func(v string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return v, nil }
	}
	if c, err := issuingFrom("", "", nil); c != nil || err != nil {
		t.Fatalf("unset: %v, %v; want no client and no error", c, err)
	}
	refusals := map[string]struct {
		mode, holder string
		key          func(context.Context) (string, error)
	}{
		"a live mode":       {"live", "ich_1", key("rk_test_x")},
		"no cardholder":     {"test", " ", key("rk_test_x")},
		"no key named":      {"test", "ich_1", nil},
		"a key unreadable":  {"test", "ich_1", func(context.Context) (string, error) { return "", errors.New("denied") }},
		"a live key":        {"test", "ich_1", key("rk_live_x")},
		"a live secret key": {"test", "ich_1", key("sk_live_x")},
		"something else":    {"test", "ich_1", key("pk_test_x")},
	}
	for name, c := range refusals {
		if got, err := issuingFrom(c.mode, c.holder, c.key); got != nil || err == nil {
			t.Errorf("%s: %v, %v; want refused", name, got, err)
		} else if strings.Contains(err.Error(), "rk_live_x") || strings.Contains(err.Error(), "sk_live_x") {
			t.Errorf("%s: the error names the key", name)
		}
	}
	got, err := issuingFrom("test", "ich_1", key(" rk_test_ok \n"))
	if err != nil || got == nil || got.Key != "rk_test_ok" || got.Cardholder != "ich_1" {
		t.Fatalf("a test key: %+v, %v", got, err)
	}
}

// planque-pay is off with no cluster; with one, every setting is needed.
func TestPayFrom(t *testing.T) {
	if p, err := payFrom("", "", "", "", "", "", nil); err != nil || p.runner != nil || p.role != "" {
		t.Errorf("unset: %+v %v", p, err)
	}
	role, proxy := "arn:aws:iam::1:role/planque-pay-task", "arn:aws:iam::1:role/planque-pay-proxy"
	p, err := payFrom("pay", "planque-pay:3", "subnet-a, subnet-b", "sg-1", role, proxy, nil)
	if err != nil || p.runner == nil || p.role != role || p.proxyRole != proxy {
		t.Fatalf("set: %+v %v", p, err)
	}
	for _, c := range [][6]string{
		{"pay", "", "subnet-a", "sg-1", role, proxy},
		{"pay", "td", "", "sg-1", role, proxy},
		{"pay", "td", "subnet-a", "", role, proxy},
		{"pay", "td", "subnet-a", "sg-1", "planque-pay-task", proxy},
		{"pay", "td", "subnet-a", "sg-1", role, ""},
	} {
		if _, err := payFrom(c[0], c[1], c[2], c[3], c[4], c[5], nil); err == nil {
			t.Errorf("%v accepted", c)
		}
	}
}
