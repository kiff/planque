package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The switch that holds a fresh sign-in for its person's yes goes on, and off again, by a deploy: deploy/aws.sh takes
// PLANQUE_FRESH_LANDED from the deploy's environment when it's given, and keeps the running function's value when it isn't.
// The test runs the script's own step that builds the function's settings, with what the function has now on its input.
func TestAFreshSignInsSwitchGoesOnAndOffByADeploy(t *testing.T) {
	script, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	const start, end = `python3 -c 'import json,os,sys; v={"PLANQUE_BASE_URL"`, `print(json.dumps({"Variables": v}))'`
	s := string(script)
	i := strings.Index(s, start)
	j := strings.Index(s[max(i, 0):], end)
	if i < 0 || j < 0 {
		t.Fatal("deploy/aws.sh has no step that builds the function's settings")
	}
	prog := s[i+len(`python3 -c '`) : i+j+len(end)-1]
	settings := func(given string, now map[string]string) (string, bool) {
		t.Helper()
		in, _ := json.Marshal(now)
		cmd := exec.Command("python3", "-c", prog, "https://planque.example", "table", "alias")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		if given != "" {
			cmd.Env = append(cmd.Env, "PLANQUE_FRESH_LANDED="+given)
		}
		cmd.Stdin = strings.NewReader(string(in))
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("the step failed: %v", err)
		}
		var got struct{ Variables map[string]string }
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("the step printed %q: %v", out, err)
		}
		v, ok := got.Variables["PLANQUE_FRESH_LANDED"]
		return v, ok
	}
	for _, c := range []struct {
		name, given, running, want string
		set                        bool
	}{
		{"turned on by a deploy", "on", "", "on", true},
		// Off is no setting at all, as on the server that never had it (deploy/settings.tsv: same on both, or on neither).
		{"turned off by a deploy while it's on", "off", "on", "", false},
		{"kept on by a deploy that doesn't name it", "", "on", "on", true},
		{"left unset by a deploy that doesn't name it", "", "", "", false},
	} {
		now := map[string]string{}
		if c.running != "" {
			now["PLANQUE_FRESH_LANDED"] = c.running
		}
		if v, ok := settings(c.given, now); v != c.want || ok != c.set {
			t.Errorf("%s: the function gets %q (set %v), not %q", c.name, v, ok, c.want)
		}
	}
}

// Any word but on or off is refused by the deploy before anything changes: kept on the function, it would leave the switch
// off while whoever deployed it takes it for on.
func TestAFreshSignInsSwitchTakesOnOrOffAlone(t *testing.T) {
	script, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	var check string
	for _, l := range strings.Split(string(script), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), `case "${PLANQUE_FRESH_LANDED:-}" in`) {
			check = l
		}
	}
	if check == "" {
		t.Fatal("deploy/aws.sh doesn't check PLANQUE_FRESH_LANDED's value")
	}
	for value, refused := range map[string]bool{"": false, "on": false, "off": false, "true": true, "ON": true, "1": true, "yes": true} {
		cmd := exec.Command("bash", "-c", check+"\necho went on")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "PLANQUE_FRESH_LANDED=" + value}
		out, err := cmd.CombinedOutput()
		if went := strings.Contains(string(out), "went on"); went == refused || (err != nil) != refused {
			t.Errorf("%q: refused is %v, want %v (%s)", value, !went, refused, out)
		}
	}
}
