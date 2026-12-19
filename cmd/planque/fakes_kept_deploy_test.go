package main

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// A bare redeploy of the test shop or the fake vendor keeps what the function
// already has: the shop's charge (its secret's ARN and accounts, with the one
// grant) and the vendor's token. Read on stdin, never as an argument; both
// "off" turns the shop's charge off; a pair given replaces the kept one
// whole; a vendor with no token to keep is refused before anything changes.
func TestTheFakesKeepTheirSettings(t *testing.T) {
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
	const kept = "arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/fakeshop-stripe-AbCdEf"
	const given = "arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/fakeshop-other-GhIjKl"
	run := func(fake, current, env string) (string, error) {
		fn := map[string]string{"shop": "demo-fakeshop", "vendor": "demo-fakevendor"}[fake]
		script := `set -euo pipefail
REGION=eu-west-1 ACCOUNT=000000000000 ROLE=` + fn + `-lambda FN=` + fn + ` TABLE=demo-fakevendor FAKE=` + fake + `
unset FAKESHOP_STRIPE_SECRET FAKESHOP_STRIPE_ACCOUNTS FAKEVENDOR_TOKEN FAKEVENDOR_DESK_KEY FAKEVENDOR_REDIRECTS
current_env='` + current + `'
` + env + `
# A value from the function's settings must never be a process's argument.
python3() { case "$*" in *tok_never_an_argument*) echo "the token went to python3 as an argument" >&2; return 9;; esac; command python3 "$@"; }
aws() {
 case "$1 $2" in
 "iam get-role") return 0;;
 "lambda get-function")
  [[ "$current_env" == null ]] && { echo "An error occurred (ResourceNotFoundException)" >&2; return 1; }
  echo "$FN";;
 "lambda get-function-configuration") echo "$current_env";;
 "secretsmanager describe-secret")
  while [[ $# -gt 0 ]]; do
   if [[ "$1" == --secret-id ]]; then
    case "$2" in demo/fakeshop-other|` + given + `) echo ` + given + `;; *) echo ` + kept + `;; esac; return
   fi
   shift
  done;;
 "iam put-role-policy")
  while [[ $# -gt 0 ]]; do
   if [[ "$1" == --policy-document ]]; then echo "POLICY $2"; return; fi
   shift
  done;;
 *) echo "unexpected deployment operation: $1 $2" >&2; return 1;;
 esac
}
` + extract("secret_settings") + "\n" + extract("kept_settings") + "\n" + extract("role") + "\n" + extract("function_env") + `
kept_settings
role
echo "ENV $(function_env https://fake.example)"
`
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		return string(out), err
	}
	grants := func(out string) []string {
		return regexp.MustCompile(`"Action":\["secretsmanager:GetSecretValue"\],"Resource":"([^"]*)"`).FindAllString(out, -1)
	}
	charging := `{"FAKESHOP_STRIPE_SECRET":"` + kept + `","FAKESHOP_STRIPE_ACCOUNTS":"acct_test1"}`

	// A bare rerun keeps the charge and its one grant.
	out, err := run("shop", charging, "")
	if err != nil || len(grants(out)) != 1 || !strings.Contains(out, `"Resource":"`+kept+`"`) ||
		!strings.Contains(out, `"FAKESHOP_STRIPE_SECRET": "`+kept+`"`) || !strings.Contains(out, `"FAKESHOP_STRIPE_ACCOUNTS": "acct_test1"`) {
		t.Fatalf("a bare rerun dropped the shop's charge: %v\n%s", err, out)
	}
	// A bare rerun keeps the shop's delivery address too, on its own.
	out, err = run("shop", `{"FAKESHOP_SHIP":"1 Rue de Test|75001|Paris"}`, "")
	if err != nil || len(grants(out)) != 0 || !strings.Contains(out, `"FAKESHOP_SHIP": "1 Rue de Test|75001|Paris"`) {
		t.Fatalf("a bare rerun dropped the shop's address: %v\n%s", err, out)
	}
	// Both "off": the charge and its grant go.
	out, err = run("shop", charging, "export FAKESHOP_STRIPE_SECRET=off FAKESHOP_STRIPE_ACCOUNTS=off")
	if err != nil || len(grants(out)) != 0 || !strings.Contains(out, `ENV {"Variables":{}}`) {
		t.Fatalf("off kept the shop's charge: %v\n%s", err, out)
	}
	// A pair given replaces the kept one whole.
	out, err = run("shop", charging, "export FAKESHOP_STRIPE_SECRET=demo/fakeshop-other FAKESHOP_STRIPE_ACCOUNTS=acct_test2")
	if err != nil || len(grants(out)) != 1 || !strings.Contains(out, `"Resource":"`+given+`"`) || strings.Contains(out, kept) || !strings.Contains(out, `"FAKESHOP_STRIPE_ACCOUNTS": "acct_test2"`) {
		t.Fatalf("a given pair didn't replace the kept one: %v\n%s", err, out)
	}
	// Half given isn't filled in from the function: refused.
	out, err = run("shop", charging, "export FAKESHOP_STRIPE_ACCOUNTS=acct_test2")
	if err == nil || strings.Contains(out, "POLICY") || !strings.Contains(out, "go together") {
		t.Fatalf("half a pair was filled in from the function: %v\n%s", err, out)
	}
	// A shop with no charge keeps none, and a new one takes none.
	for _, current := range []string{"{}", "null"} {
		out, err = run("shop", current, "")
		if err != nil || strings.Contains(out, "secretsmanager") || !strings.Contains(out, `ENV {"Variables":{}}`) {
			t.Fatalf("a charge appeared from nowhere (%s): %v\n%s", current, err, out)
		}
	}

	// The vendor keeps its token, read on stdin, its redirects and its desk key.
	out, err = run("vendor", `{"FAKEVENDOR_TOKEN":"tok_never_an_argument","FAKEVENDOR_REDIRECTS":"https://other.example/cb","FAKEVENDOR_DESK_KEY":"desk"}`, "")
	if err != nil || !strings.Contains(out, `"FAKEVENDOR_TOKEN": "tok_never_an_argument"`) || !strings.Contains(out, `"FAKEVENDOR_REDIRECTS": "https://other.example/cb"`) || !strings.Contains(out, `"FAKEVENDOR_DESK_KEY": "desk"`) {
		t.Fatalf("a bare rerun dropped the vendor's settings: %v\n%s", err, out)
	}
	// None kept: the redirects are the default.
	out, err = run("vendor", `{"FAKEVENDOR_TOKEN":"tok_never_an_argument"}`, "")
	if err != nil || !strings.Contains(out, `"FAKEVENDOR_REDIRECTS": "https://planque.kiff.dev/oauth/callback"`) {
		t.Fatalf("the vendor's default redirects: %v\n%s", err, out)
	}
	// One given wins.
	out, err = run("vendor", `{"FAKEVENDOR_TOKEN":"tok_never_an_argument"}`, "export FAKEVENDOR_TOKEN=tok_new")
	if err != nil || !strings.Contains(out, `"FAKEVENDOR_TOKEN": "tok_new"`) {
		t.Fatalf("a given token wasn't taken: %v\n%s", err, out)
	}
	// None to keep and none given: refused before any policy.
	for _, current := range []string{"{}", "null"} {
		out, err = run("vendor", current, "")
		if err == nil || strings.Contains(out, "POLICY") || !strings.Contains(out, "nothing was changed") {
			t.Fatalf("a vendor went up without a token (%s): %v\n%s", current, err, out)
		}
	}
}
