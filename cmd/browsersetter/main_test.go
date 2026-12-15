package main

import "testing"

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// The setter starts only with its cluster, service, table, region and both
// bounds set, the minimum at most the maximum.
func TestTheSetterNeedsItsSettings(t *testing.T) {
	good := map[string]string{"BROWSER_CLUSTER": "planque-browser", "BROWSER_SERVICE": "planque-browser",
		"PLANQUE_TABLE": "planque", "AWS_REGION": "eu-west-1", "BROWSER_MIN_TASKS": "1", "BROWSER_MAX_TASKS": "10"}
	s, err := fromEnv(env(good))
	if err != nil || s.Min != 1 || s.Max != 10 || s.Cluster != "planque-browser" {
		t.Fatalf("%+v, %v", s, err)
	}
	for k, v := range map[string]string{"BROWSER_CLUSTER": "", "BROWSER_SERVICE": "", "PLANQUE_TABLE": "", "AWS_REGION": "",
		"BROWSER_MIN_TASKS": "", "BROWSER_MAX_TASKS": "0"} {
		bad := map[string]string{}
		for gk, gv := range good {
			bad[gk] = gv
		}
		bad[k] = v
		if _, err := fromEnv(env(bad)); err == nil {
			t.Errorf("%s=%q: taken", k, v)
		}
	}
	for _, pair := range [][2]string{{"11", "10"}, {"-1", "3"}, {"1", "1.5"}, {"1", "11"}} {
		bad := map[string]string{}
		for gk, gv := range good {
			bad[gk] = gv
		}
		bad["BROWSER_MIN_TASKS"], bad["BROWSER_MAX_TASKS"] = pair[0], pair[1]
		if _, err := fromEnv(env(bad)); err == nil {
			t.Errorf("min %s, max %s: taken", pair[0], pair[1])
		}
	}
}

// check-roles needs the setter's role read back, and refuses a wider grant on any of the three.
func TestCheckRolesNeedsTheSettersRoleAndRefusesWiderGrants(t *testing.T) {
	files := map[string][]byte{
		"setter":  []byte(`{"Statement":[{"Effect":"Allow","Action":"ecs:UpdateService","Resource":"arn:aws:ecs:r:1:service/c/s"}]}`),
		"planque": []byte(`{"Statement":[{"Effect":"Allow","Action":"lambda:InvokeFunction","Resource":"arn:aws:lambda:r:1:function:f"}]}`),
		"wide":    []byte(`{"Statement":[{"Effect":"Allow","Action":"ecs:*","Resource":"*"}]}`),
	}
	read := func(f string) ([]byte, error) { return files[f], nil }
	base := []string{"r", "1", "c", "s", "t", "f", "p"}
	if err := checkRoles(append(base, "setter=setter", "planque=planque"), read); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"planque=planque"}, {"setter=wide"}, {"setter=setter", "planque=wide"}, {"setter=setter", "worker=wide"}, {"setter=setter", "other=planque"}} {
		if err := checkRoles(append(append([]string{}, base...), bad...), read); err == nil {
			t.Errorf("%v: passed", bad)
		}
	}
}
