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
// there's nothing earlier, or no alias at all. A version keeps its settings
// too, so when the two versions' settings differ it names them, never their
// values, and moves nothing unless --with-config. publish_live makes the alias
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
alias_at=7 versions="\$LATEST	3	5	7	8" stuck="" other_env="" unread=""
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
 "lambda get-function-configuration")
  v=""; while [[ $# -gt 0 ]]; do if [[ "$1" == --qualifier ]]; then v=$2; fi; shift; done
  [[ "$v" != "$unread" ]] || return 1
  if [[ "$other_env" == bothnull ]]; then echo null; return; fi
  if [[ "$v" == 7 || -z "$other_env" ]]; then echo '{"KIFF_API":"https://kiff.example","PLANQUE_ENFORCE_PINS":"on","PLANQUE_SECRET":"sealed-value-1"}'
  elif [[ "$other_env" == none ]]; then echo null
  else echo '{"KIFF_API":"https://kiff.example","PLANQUE_SECRET":"sealed-value-0"}'; fi;;
 "lambda publish-version") echo 9;;
 "lambda get-policy") echo "ARGS $*";;
 *) echo "unexpected deployment operation: $1 $2" >&2; return 1;;
 esac
}
` + extract("lambda_q") + "\n" + extract("publish_live") + "\n" + extract("version_env") + "\n" + extract("config_diff") + "\n" + extract("rollback") + "\n" + call + "\n"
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
		"two versions named":  {"", "rollback 3 5"},
		"settings unread":     {"unread=5", "rollback ''"},
		"settings differ":     {"other_env=1", "rollback ''"},
		"no settings back":    {"other_env=none", "rollback ''"},
	} {
		if out, err := run(c[0], c[1]); err == nil {
			t.Errorf("%s: rolled back\n%s", name, out)
		} else if name != "the alias stays put" && strings.Contains(out, "UPDATE") {
			t.Errorf("%s: the alias moved\n%s", name, out)
		}
	}
	// Settings that differ are named, never their values; --with-config goes back with them.
	out, _ := run("other_env=1", "rollback ''")
	if !strings.Contains(out, "PLANQUE_ENFORCE_PINS") || !strings.Contains(out, "PLANQUE_SECRET") || strings.Contains(out, "KIFF_API") {
		t.Errorf("the names that differ: %s", out)
	}
	if strings.Contains(out, "sealed-value") || strings.Contains(out, "\"on\"") {
		t.Errorf("a setting's value was printed: %s", out)
	}
	if out, _ := run("unread=5", "rollback ''"); !strings.Contains(out, "version 5's settings couldn't be read") {
		t.Errorf("settings unread: %s", out)
	}
	// Neither version has settings: nothing differs, so it goes back.
	if out, err := run("other_env=bothnull", "rollback ''"); err != nil || !strings.Contains(out, "UPDATE 5") {
		t.Errorf("no settings on either: %v\n%s", err, out)
	}
	for _, call := range []string{"rollback '' --with-config", "rollback --with-config 5"} {
		if out, err := run("other_env=1", call); err != nil || !strings.Contains(out, "UPDATE 5") || strings.Contains(out, "sealed-value") {
			t.Errorf("%s: %v\n%s", call, err, out)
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
