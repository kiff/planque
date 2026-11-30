package main

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// deploy/aws.sh's rollback moves the live alias back without a build or an
// upload: by default to the newest published version older than the one
// live, or to the version named; it reads the alias back and refuses when
// there's nothing earlier, or no alias at all. publish_live makes the alias
// the first time and moves it after, and lambda_q names the alias only when
// there is one. Run with the script's own bash, against a stand-in aws.
func TestARollbackMovesTheLiveAliasBack(t *testing.T) {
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
	run := func(setup, call string) (string, error) {
		script := `set -euo pipefail
FN=demo LIVE=live
alias_at=7 versions="\$LATEST	3	5	7	8" stuck=""
` + setup + `
aws() {
 case "$1 $2" in
 "lambda get-alias")
  if [[ " $* " == *" --name live "* && -n "$alias_at" ]]; then echo "$alias_at"; else return 1; fi;;
 "lambda list-versions-by-function") echo "$versions";;
 "lambda update-alias")
  while [[ $# -gt 0 ]]; do if [[ "$1" == --function-version ]]; then [[ -n "$stuck" ]] || alias_at=$2; echo "UPDATE $2" >&2; fi; shift; done;;
 "lambda create-alias")
  while [[ $# -gt 0 ]]; do if [[ "$1" == --function-version ]]; then alias_at=$2; echo "CREATE $2" >&2; fi; shift; done;;
 "lambda publish-version") echo 9;;
 "lambda get-policy") echo "ARGS $*";;
 *) echo "unexpected deployment operation: $1 $2" >&2; return 1;;
 esac
}
` + extract("lambda_q") + "\n" + extract("publish_live") + "\n" + extract("rollback") + "\n" + call + "\n"
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		return string(out), err
	}

	// The newest earlier version, not the oldest, and never $LATEST or a later one.
	if out, err := run("", "rollback ''"); err != nil || !strings.Contains(out, "UPDATE 5") || !strings.Contains(out, "live: version 7 -> 5") {
		t.Errorf("by default: %v\n%s", err, out)
	}
	if out, err := run("", "rollback 3"); err != nil || !strings.Contains(out, "live: version 7 -> 3") {
		t.Errorf("a version named: %v\n%s", err, out)
	}
	for name, c := range map[string][2]string{
		"no earlier version":  {"versions=\"\\$LATEST\t7\"", "rollback ''"},
		"the version live":    {"", "rollback 7"},
		"not a version":       {"", "rollback '$LATEST'"},
		"no alias":            {"LIVE=''", "rollback ''"},
		"the alias stays put": {"stuck=1", "rollback ''"},
	} {
		if out, err := run(c[0], c[1]); err == nil {
			t.Errorf("%s: rolled back\n%s", name, out)
		}
	}
	// The alias is made the first time, then moved; lambda_q names it only when there is one.
	if out, err := run("alias_at=''", "publish_live; publish_live"); err != nil || !strings.Contains(out, "CREATE 9") || !strings.Contains(out, "UPDATE 9") {
		t.Errorf("publish_live: %v\n%s", err, out)
	}
	if out, _ := run("", "lambda_q get-policy --function-name demo"); !strings.Contains(out, "--qualifier live") {
		t.Errorf("lambda_q with an alias: %s", out)
	}
	if out, _ := run("LIVE=''", "lambda_q get-policy --function-name demo"); strings.Contains(out, "--qualifier") {
		t.Errorf("lambda_q without one: %s", out)
	}
}
