package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// A bare rerun of deploy/aws.sh, with nothing in its environment, grants
// GetSecretValue on every secret the function's settings name, and checks
// each: kept_settings, role and check_secrets read one list
// (secret_settings), so a setting can't be kept on the function and dropped
// from the role, as the Eval connector's key was. Leaving any one name off
// that list fails this test.
func TestARerunKeepsEverySecretItReadsGranted(t *testing.T) {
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
	list := extract("secret_settings")
	names := strings.Fields(regexp.MustCompile(`echo ([A-Z_ ]+)`).FindStringSubmatch(list)[1])
	for _, want := range []string{"PLANQUE_SECRET", "PLANQUE_EVAL_CONNECTOR_SECRET", "PLANQUE_ISSUING_SECRET", "PLANQUE_KIFF_CLASSIFY_SECRET"} {
		if !strings.Contains(" "+strings.Join(names, " ")+" ", " "+want+" ") {
			t.Fatalf("secret_settings leaves out %s: %v", want, names)
		}
	}
	// The function as it runs: every secret setting, each naming its own
	// secret, beside the settings each one goes with.
	current := map[string]string{
		"PLANQUE_KIFF_EVENT_URL": "https://api.example/v1/planque/refund-events",
		"PLANQUE_PICTURES_URL":   "https://tafs.example/v1/pictures",
		"PLANQUE_DOOR_URL":       "https://receiver.example/v1/doors/planque",
	}
	// KIFF's classing key is for a planque with no event secret (the test
	// stack): the deploy refuses it beside PLANQUE_KIFF_EVENT_SECRET or
	// PLANQUE_SECRET, so it has its own function below.
	const classify = "PLANQUE_KIFF_CLASSIFY_SECRET"
	for _, n := range names {
		if n == classify {
			continue
		}
		current[n] = "demo/" + strings.ToLower(n)
	}
	env, _ := json.Marshal(current)

	// run deploys with secret_settings as given (and check_secrets as given),
	// and answers the secrets the role was granted and the ones check_secrets
	// itself looked up: role resolves each secret too, so only the lookups
	// before role starts are counted as checked.
	run := func(settings, checks string) (granted, checked []string) {
		script := `set -euo pipefail
# check_secrets keeps describe-secret's stderr in its own answer, so the
# fake reports each lookup on fd 3, which reaches this test either way.
exec 3>&2
REGION=eu-west-1 ACCOUNT=000000000000 ROLE=demo-lambda FN=demo TABLE=demo ALIAS=alias/demo FAKE=""
for n in $(env | sed -n 's/^\(PLANQUE_[A-Z_]*\)=.*/\1/p'); do unset "$n"; done
current_env='` + string(env) + `'
aws() {
 case "$1 $2" in
 "iam get-role") return 0;;
 "lambda get-function") echo demo;;
 "lambda get-function-configuration") echo "$current_env";;
 "kms describe-key") echo arn:aws:kms:eu-west-1:000000000000:key/demo;;
 "secretsmanager describe-secret")
  while [[ $# -gt 0 ]]; do
   if [[ "$1" == --secret-id ]]; then echo "CHECKED $2" >&3; echo "arn:aws:secretsmanager:eu-west-1:000000000000:secret:$2-AbCdEf"; return 0; fi
   shift
  done;;
 "iam put-role-policy")
  while [[ $# -gt 0 ]]; do [[ "$1" == --policy-document ]] && echo "POLICY $2"; shift; done;;
 *) echo "unexpected aws $1 $2" >&2; return 1;;
 esac
}
` + settings + "\n" + extract("kept_settings") + "\n" + checks + "\n" + extract("role") + `
kept_settings
check_secrets
echo ROLE-STARTS >&3
role
`
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("the rerun failed: %v\n%s", err, out)
		}
		inRole := false
		for _, line := range strings.Split(string(out), "\n") {
			if line == "ROLE-STARTS" {
				inRole = true
			}
			if c, ok := strings.CutPrefix(line, "CHECKED "); ok && !inRole {
				checked = append(checked, c)
			}
			if p, ok := strings.CutPrefix(line, "POLICY "); ok {
				var policy struct {
					Statement []struct {
						Action   []string
						Resource string
					}
				}
				if json.Unmarshal([]byte(p), &policy) != nil {
					t.Fatalf("invalid policy: %s", p)
				}
				for _, s := range policy.Statement {
					if len(s.Action) == 1 && s.Action[0] == "secretsmanager:GetSecretValue" && !strings.HasSuffix(s.Resource, "/*") {
						granted = append(granted, strings.TrimSuffix(strings.TrimPrefix(s.Resource, "arn:aws:secretsmanager:eu-west-1:000000000000:secret:"), "-AbCdEf"))
					}
				}
			}
		}
		return granted, checked
	}
	// Every secret the function names, checked by check_secrets and granted,
	// nothing more.
	want := func(skip string) []string {
		var w []string
		for _, n := range names {
			if n != skip && n != classify {
				w = append(w, "demo/"+strings.ToLower(n))
			}
		}
		sort.Strings(w)
		return w
	}
	same := func(got []string, w []string) bool {
		got = append([]string(nil), got...)
		sort.Strings(got)
		return strings.Join(got, " ") == strings.Join(w, " ")
	}
	checks := extract("check_secrets")
	if !strings.Contains(checks, "$(secret_settings)") {
		t.Fatal("check_secrets doesn't read secret_settings")
	}
	granted, checked := run(list, checks)
	if !same(granted, want("")) {
		t.Fatalf("a bare rerun granted %v, the function names %v", granted, want(""))
	}
	if !same(checked, want("")) {
		t.Fatalf("a bare rerun checked %v, the function names %v", checked, want(""))
	}
	// The test's own reach: with any one name left off the list, the role
	// loses that grant, and the comparison above would fail.
	for _, n := range names {
		if n == classify {
			continue
		}
		var rest []string
		for _, m := range names {
			if m != n {
				rest = append(rest, m)
			}
		}
		short := "secret_settings() {\n  echo " + strings.Join(rest, " ") + "\n}"
		got, _ := run(short, checks)
		if same(got, want("")) || !same(got, want(n)) {
			t.Fatalf("without %s on the list, the role still granted %v", n, got)
		}
		// check_secrets alone skipping that name is caught too, though role
		// still resolves it.
		_, gotChecked := run(list, strings.Replace(checks, "$(secret_settings)", strings.Join(rest, " "), 1))
		if same(gotChecked, want("")) || !same(gotChecked, want(n)) {
			t.Fatalf("with check_secrets skipping %s, it still checked %v", n, gotChecked)
		}
	}
	// The test stack's planque: KIFF's classing key and no event secret. A
	// bare rerun grants and checks it, as any other secret it names.
	testStack, _ := json.Marshal(map[string]string{classify: "demo/" + strings.ToLower(classify)})
	env = testStack
	granted, checked = run(list, checks)
	if w := []string{"demo/" + strings.ToLower(classify)}; !same(granted, w) || !same(checked, w) {
		t.Fatalf("the test stack's rerun granted %v and checked %v, want %v", granted, checked, w)
	}
}
