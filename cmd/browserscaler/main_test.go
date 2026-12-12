package main

import (
	"log/slog"
	"testing"
)

func TestTheSettersSettingsAreChecked(t *testing.T) {
	good := map[string]string{"BROWSER_CLUSTER": "w", "BROWSER_SERVICE": "worker", "BROWSER_MIN_TASKS": "1", "BROWSER_MAX_TASKS": "10",
		"PLANQUE_TABLE": "planque", "PLANQUE_ROLE": "planque-fn", "AWS_REGION": "eu-west-1"}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	s, role, err := setterFromEnv(env(good), slog.Default())
	if err != nil || role != "planque-fn" || s.Min != 1 || s.Max != 10 || s.Cluster != "w" || s.Service != "worker" {
		t.Fatalf("good: %+v %q %v", s, role, err)
	}
	for k, v := range map[string]string{"BROWSER_MAX_TASKS": "11", "BROWSER_MIN_TASKS": "x", "PLANQUE_ROLE": "arn:aws:iam::1:role/planque-fn",
		"PLANQUE_TABLE": "", "BROWSER_SERVICE": "", "AWS_REGION": "", "BROWSER_MIN_TASKS ": ""} {
		bad := map[string]string{}
		for gk, gv := range good {
			bad[gk] = gv
		}
		bad[k] = v
		if k == "BROWSER_MIN_TASKS " {
			bad["BROWSER_MIN_TASKS"] = "11"
		}
		if _, _, err := setterFromEnv(env(bad), slog.Default()); err == nil {
			t.Fatalf("%s=%q: accepted", k, v)
		}
	}
}
