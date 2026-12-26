package main

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// deploy/aws.sh's rollback moves the live alias back without a build or an
// upload: by default to the newest published version older than the one
// live, or to the version named; it reads the alias back and refuses when
// there's nothing earlier, or no alias at all. A version keeps its settings
// too, so when the two versions' settings differ it names them, never their
// values, and moves nothing unless --with-config. When the version it goes
// back to leaves out fewer links than the one live, by the list each one's
// code carries, it names those and moves nothing unless --with-links.
// publish_live makes the alias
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
	codes := t.TempDir()
	// code is a version's zip, its list of the links it leaves out holding these lines; with no line, it carries no list.
	code := func(version string, leavesOut ...string) {
		f, err := os.Create(filepath.Join(codes, version+".zip"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		z := zip.NewWriter(f)
		defer z.Close()
		if _, err := z.Create("bootstrap"); err != nil {
			t.Fatal(err)
		}
		if len(leavesOut) == 0 {
			return
		}
		w, err := z.Create("links-left-out.tsv")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("# app\ttool\twhere\n" + strings.Join(leavesOut, "\n") + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	const pays, signs, signsAndShows = "shop\tGET_ORDER\tin pay_url", "drive\tGET_FILE\tsigned", "drive\tGET_FILE\tsigned, in view_url"
	for _, v := range []string{"3", "5", "7"} {
		code(v, pays, signs)
	}
	run := func(setup, call string) (string, error) {
		script := `set -euo pipefail
FN=demo LIVE=live zips='` + codes + `'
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
 "lambda get-function")
  while [[ $# -gt 0 ]]; do if [[ "$1" == --qualifier ]]; then echo "$2"; fi; shift; done;;
 "lambda publish-version") echo 9;;
 "lambda get-policy") echo "ARGS $*";;
 *) echo "unexpected deployment operation: $1 $2" >&2; return 1;;
 esac
}
curl() { cp "$zips/$4.zip" "$6"; } # curl -sf --max-time 60 <version> -o <file>
` + extract("lambda_q") + "\n" + extract("publish_live") + "\n" + extract("version_env") + "\n" + extract("config_diff") + "\n" + extract("version_code") + "\n" + extract("links_fewer") + "\n" + extract("rollback") + "\n" + call + "\n"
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
	// The two versions' lists of the links they leave out, 5's and 7's.
	for _, c := range []struct {
		name       string
		then, live []string
		call       string
		names      string // what's named; "" where it goes back
	}{
		{"the same, in another order", []string{signs, pays}, []string{pays, signs}, "rollback ''", ""},
		{"more than today", []string{pays, signs}, []string{signs}, "rollback ''", ""},
		{"one fewer", []string{signs}, []string{pays, signs}, "rollback ''", "GET_ORDER"},
		{"one place fewer in the same answer", []string{pays, signs}, []string{pays, signsAndShows}, "rollback ''", "view_url"},
		{"one fewer, for settings alone", []string{signs}, []string{pays, signs}, "rollback '' --with-config", "GET_ORDER"},
		{"one fewer, and KIFF asks for it again", []string{signs}, []string{pays, signs}, "rollback '' --with-links", ""},
		{"the earlier one says none", nil, []string{pays}, "rollback ''", "can't be compared"},
		{"the live one says none", []string{pays}, nil, "rollback ''", "can't be compared"},
		{"neither says, and KIFF asks for them all", nil, nil, "rollback '' --with-links", ""},
	} {
		code("5", c.then...)
		code("7", c.live...)
		out, err := run("", c.call)
		if moved := strings.Contains(out, "UPDATE"); moved != (c.names == "") || moved != (err == nil) || !strings.Contains(out, c.names) {
			t.Errorf("%s: %v\n%s", c.name, err, out)
		}
		if c.name == "one fewer" && strings.Contains(out, "GET_FILE") {
			t.Errorf("a link that both leave out is named: %s", out)
		}
	}
	// Code that can't be read isn't compared, whatever is said beside it; and other settings are refused all the same.
	code("7", pays)
	if out, err := run("other_env=1", "rollback '' --with-links"); err == nil || strings.Contains(out, "UPDATE") {
		t.Errorf("other settings, with --with-links: %s", out)
	}
	if err := os.WriteFile(filepath.Join(codes, "5.zip"), []byte("no zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run("", "rollback '' --with-links"); err == nil || strings.Contains(out, "UPDATE") {
		t.Errorf("code that's no zip: %s", out)
	}
	if err := os.Remove(filepath.Join(codes, "5.zip")); err != nil {
		t.Fatal(err)
	}
	if out, err := run("", "rollback '' --with-links"); err == nil || strings.Contains(out, "UPDATE") {
		t.Errorf("code that can't be read: %s", out)
	}
	// CI publishes what this script does, so its versions carry the list too.
	ci, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	packs := regexp.MustCompile(`zip -q function\.zip bootstrap (server-apps\.json.*)\)`)
	ours, theirs := packs.FindSubmatch(raw), packs.FindSubmatch(ci)
	if ours == nil || theirs == nil || string(ours[1]) != string(theirs[1]) || !slices.Contains(strings.Fields(string(ours[1])), "links-left-out.tsv") {
		t.Errorf("aws.sh packs %s, and CI %s", ours, theirs)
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
