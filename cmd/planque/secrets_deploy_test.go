package main

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// deploy/aws.sh names, before any write, each setting whose secret isn't
// there; a check that fails for another reason stops the run as well; "off"
// (unset by kept_settings) or a secret that's there passes.
func TestTheDeployNamesASecretThatIsntThere(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	raw, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	check := regexp.MustCompile(`(?ms)^check_secrets\(\) \{.*?^\}`).FindString(string(raw))
	list := regexp.MustCompile(`(?ms)^secret_settings\(\) \{.*?^\}`).FindString(string(raw))
	if check == "" || list == "" {
		t.Fatal("deployment function missing: check_secrets or secret_settings")
	}
	check = list + "\n" + check
	run := func(env string) (string, error) {
		script := `set -euo pipefail
unset PLANQUE_SECRET PLANQUE_COMPOSIO_SECRET PLANQUE_DOOR_SECRET PLANQUE_KIFF_EVENT_SECRET PLANQUE_PICTURES_KEY PLANQUE_EVAL_CONNECTOR_SECRET PLANQUE_ISSUING_SECRET PLANQUE_KIFF_CLASSIFY_SECRET
` + env + `
aws() {
 case "$1 $2" in
 "secretsmanager describe-secret")
  case "$4" in
  gone/*) echo "An error occurred (ResourceNotFoundException) when calling the DescribeSecret operation" >&2; return 254;;
  slow/*) echo "An error occurred (ThrottlingException)" >&2; return 254;;
  *) echo "arn:aws:secretsmanager:eu-west-1:000000000000:secret:$4-AbCdEf";;
  esac;;
 *) echo "WROTE $1 $2"; return 1;;
 esac
}
` + check + `
check_secrets
echo PASSED
`
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		return string(out), err
	}
	out, err := run("export PLANQUE_SECRET=planque PLANQUE_PICTURES_KEY=tafs/pictures")
	if err != nil || !strings.Contains(out, "PASSED") {
		t.Fatalf("secrets that are there: %v\n%s", err, out)
	}
	out, err = run("export PLANQUE_SECRET=planque PLANQUE_COMPOSIO_SECRET=gone/composio PLANQUE_DOOR_SECRET=gone/handoff PLANQUE_KIFF_EVENT_SECRET=gone/events")
	if err == nil || strings.Contains(out, "PASSED") || strings.Contains(out, "WROTE") ||
		!strings.Contains(out, "these settings name a secret that isn't there: PLANQUE_COMPOSIO_SECRET PLANQUE_DOOR_SECRET PLANQUE_KIFF_EVENT_SECRET.") ||
		!strings.Contains(out, "nothing was changed") || strings.Contains(out, "gone/") {
		t.Fatalf("missing secrets: %v\n%s", err, out)
	}
	out, err = run("export PLANQUE_SECRET=slow/planque")
	if err == nil || strings.Contains(out, "PASSED") || !strings.Contains(out, "PLANQUE_SECRET's secret couldn't be checked; nothing was changed") {
		t.Fatalf("a check that failed: %v\n%s", err, out)
	}
	out, err = run("")
	if err != nil || !strings.Contains(out, "PASSED") {
		t.Fatalf("no secrets named: %v\n%s", err, out)
	}
}
