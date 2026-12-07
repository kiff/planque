package main

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// A rerun that doesn't say PLANQUE_CHROME_RELAY keeps the relay the function
// has: its settings naming the WebSocket endpoint make the run "on", so the
// role keeps the statements to sign steps and post to the Chrome. Given, the
// setting is as given; a fake never has the relay; a function confirmed
// missing has none; any other failure to read it stops the run.
func TestARerunKeepsTheChromeRelay(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	raw, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	extract := func(name string) string {
		v := regexp.MustCompile(`(?ms)^` + name + `\(\) \{.*?^\}`).FindString(string(raw))
		if v == "" {
			t.Fatal("deployment function missing: " + name)
		}
		return v
	}
	run := func(relay, fake, answer string) (string, error) {
		script := `set -euo pipefail
FN=demo RELAY='` + relay + `' FAKE='` + fake + `'
aws() {
 case "$1 $2" in
 "lambda get-function-configuration")
  case '` + answer + `' in
  missing) echo "An error occurred (ResourceNotFoundException)" >&2; return 254;;
  throttled) echo "An error occurred (TooManyRequestsException)" >&2; return 254;;
  warned) echo "WARNING: this CLI is old" >&2; echo None;;
  *) echo '` + answer + `';;
  esac;;
 *) echo "unexpected deployment operation: $1 $2" >&2; return 1;;
 esac
}
` + extract("relay_setting") + `
RELAY=$(relay_setting) || exit 1
echo "RELAY=[$RELAY]"
`
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		return string(out), err
	}
	for _, c := range []struct{ relay, fake, answer, want string }{
		{"", "", "https://abc123.execute-api.eu-west-1.amazonaws.com/v1", "RELAY=[on]"},
		{"", "", "None", "RELAY=[]"},
		{"", "", "missing", "RELAY=[]"},
		{"off", "", "https://abc123.execute-api.eu-west-1.amazonaws.com/v1", "RELAY=[off]"},
		{"on", "", "None", "RELAY=[on]"},
		{"", "shop", "https://abc123.execute-api.eu-west-1.amazonaws.com/v1", "RELAY=[]"},
		// A warning beside a read that worked is never an endpoint.
		{"", "", "warned", "RELAY=[]"},
	} {
		out, err := run(c.relay, c.fake, c.answer)
		if err != nil || !strings.Contains(out, c.want) {
			t.Errorf("relay %q, fake %q, function %q: want %s, got %v\n%s", c.relay, c.fake, c.answer, c.want, err, out)
		}
	}
	if out, err := run("", "", "throttled"); err == nil || strings.Contains(out, "RELAY=[") {
		t.Errorf("a failed read went on: %v\n%s", err, out)
	}

	// up decides the relay before the role, the step key and the API are made.
	up := extract("up")
	at := strings.Index(up, "RELAY=$(relay_setting) || exit 1")
	for _, step := range []string{"\n  role\n", "stepkey; wsapi", "stepkeypolicy", "function_env"} {
		if i := strings.Index(up, step); at < 0 || i < 0 || i < at {
			t.Errorf("up doesn't decide the relay before %q", strings.TrimSpace(step))
		}
	}
}
