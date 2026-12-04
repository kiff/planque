package main

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"testing"

	"github.com/kiff/planque/internal/connector/evalconnect"
)

// envOf is a getenv over m.
func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// secrets records which secrets buildConnectors asked for, and serves each as
// its name, so a test can tell where a key came from.
type secrets struct{ asked []string }

func (s *secrets) read(name, reference, field string) func(context.Context) (string, error) {
	s.asked = append(s.asked, name+"|"+reference+"|"+field)
	return func(context.Context) (string, error) {
		if reference == "" && name != "composio_api_key" {
			return "", errors.New("no secret")
		}
		return "from-store:" + name + ":" + reference + ":" + field, nil
	}
}

func ids(m map[string]map[string]bool) []string {
	out := []string{}
	for id := range m {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Production's switch is off: with neither setting, the map holds Composio
// only, and nothing is gated.
func TestWithoutTheSwitchOnlyComposioIsAConnector(t *testing.T) {
	for _, env := range []map[string]string{
		{"PLANQUE_COMPOSIO_SECRET": "arn:composio"},
		{"PLANQUE_COMPOSIO_SECRET": "arn:composio", "PLANQUE_EVAL_CONNECTOR_SECRET": "arn:eval"},
		{"PLANQUE_COMPOSIO_SECRET": "arn:composio", "PLANQUE_EVAL_CONNECTOR_URL": "  "},
	} {
		var s secrets
		got, gated, err := buildConnectors(envOf(env), s.read, false, http.DefaultClient)
		if err != nil {
			t.Fatalf("%v: %v", env, err)
		}
		if len(got) != 1 || got["composio"] == nil {
			t.Fatalf("%v: connectors %v", env, got)
		}
		if len(gated) != 0 {
			t.Fatalf("%v: gated %v", env, ids(gated))
		}
	}
	// With the one secret and nothing else, still Composio only.
	var s secrets
	got, gated, err := buildConnectors(envOf(nil), s.read, true, http.DefaultClient)
	if err != nil || len(got) != 1 || got["composio"] == nil || len(gated) != 0 {
		t.Fatalf("%v %v %v", err, got, gated)
	}
	// With no Composio secret either, no connector at all.
	got, gated, err = buildConnectors(envOf(nil), s.read, false, http.DefaultClient)
	if err != nil || len(got) != 0 || len(gated) != 0 {
		t.Fatalf("%v %v %v", err, got, gated)
	}
}

// Tenants without the URL: no fake, and planque starts.
func TestTenantsWithoutTheURLAreNoFake(t *testing.T) {
	var s secrets
	got, gated, err := buildConnectors(envOf(map[string]string{
		"PLANQUE_COMPOSIO_SECRET":        "arn:composio",
		"PLANQUE_EVAL_CONNECTOR_TENANTS": "tenants:eval_a",
	}), s.read, false, http.DefaultClient)
	if err != nil || got[evalconnect.ProviderID] != nil || len(got) != 1 || len(gated) != 0 {
		t.Fatalf("%v %v %v", err, got, ids(gated))
	}
}

// The URL without tenants, or either one malformed: planque doesn't start.
func TestTheSwitchHalfSetOrMalformedStopsPlanque(t *testing.T) {
	for _, env := range []map[string]string{
		{"PLANQUE_EVAL_CONNECTOR_URL": "https://eval.example"},
		{"PLANQUE_EVAL_CONNECTOR_URL": "https://eval.example", "PLANQUE_EVAL_CONNECTOR_TENANTS": "  "},
		{"PLANQUE_EVAL_CONNECTOR_URL": "https://eval.example", "PLANQUE_EVAL_CONNECTOR_TENANTS": "eval_a"},
		{"PLANQUE_EVAL_CONNECTOR_URL": "https://eval.example", "PLANQUE_EVAL_CONNECTOR_TENANTS": "tenants:"},
		{"PLANQUE_EVAL_CONNECTOR_URL": "https://eval.example", "PLANQUE_EVAL_CONNECTOR_TENANTS": "tenants:eval_a,../x"},
		{"PLANQUE_EVAL_CONNECTOR_URL": "http://eval.example", "PLANQUE_EVAL_CONNECTOR_TENANTS": "tenants:eval_a"},
		{"PLANQUE_EVAL_CONNECTOR_URL": "https://eval.example/connect", "PLANQUE_EVAL_CONNECTOR_TENANTS": "tenants:eval_a"},
		{"PLANQUE_EVAL_CONNECTOR_URL": "https://u:p@eval.example", "PLANQUE_EVAL_CONNECTOR_TENANTS": "tenants:eval_a"},
		{"PLANQUE_EVAL_CONNECTOR_URL": "eval.example", "PLANQUE_EVAL_CONNECTOR_TENANTS": "tenants:eval_a"},
	} {
		env["PLANQUE_COMPOSIO_SECRET"] = "arn:composio"
		var s secrets
		if got, gated, err := buildConnectors(envOf(env), s.read, false, http.DefaultClient); err == nil {
			t.Fatalf("%v: started with %v %v", env, got, ids(gated))
		}
	}
}

// With both set, the fake is on, gated to exactly the tenants named, and its
// key comes from the secret store, never from the environment.
func TestTheSwitchOnGatesTheFakeToItsTenants(t *testing.T) {
	var s secrets
	got, gated, err := buildConnectors(envOf(map[string]string{
		"PLANQUE_COMPOSIO_SECRET":        "arn:composio",
		"PLANQUE_EVAL_CONNECTOR_URL":     "https://eval.example",
		"PLANQUE_EVAL_CONNECTOR_TENANTS": "tenants:eval_a, eval_b",
		"PLANQUE_EVAL_CONNECTOR_SECRET":  "arn:eval",
	}), s.read, false, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["composio"] == nil || got[evalconnect.ProviderID] == nil {
		t.Fatalf("connectors %v", got)
	}
	if len(gated) != 1 || len(gated[evalconnect.ProviderID]) != 2 || !gated[evalconnect.ProviderID]["eval_a"] || !gated[evalconnect.ProviderID]["eval_b"] {
		t.Fatalf("gated %v", gated)
	}
	if _, ok := gated["composio"]; ok {
		t.Fatal("composio gated")
	}
	c := got[evalconnect.ProviderID].(*evalconnect.Client)
	if c.Base != "https://eval.example" {
		t.Fatalf("base %q", c.Base)
	}
	key, err := c.Key(context.Background())
	if err != nil || key != "from-store:eval_connector_key:arn:eval:key" {
		t.Fatalf("key %q %v", key, err)
	}
}
