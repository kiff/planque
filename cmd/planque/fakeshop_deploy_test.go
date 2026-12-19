package main

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// The test shop's charge key goes by reference only: its role may read that
// one secret and nothing else, its settings carry the secret's ARN and the
// test accounts (never the key), half of the pair is refused before any
// change, and with neither the shop takes no setting and reads no secret.
func TestTheShopsChargeKeyIsReadByReferenceOnly(t *testing.T) {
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
	run := func(env string) (string, error) {
		script := `set -euo pipefail
REGION=eu-west-1 ACCOUNT=000000000000 ROLE=demo-fakeshop-lambda FN=demo-fakeshop FAKE=shop
unset FAKESHOP_STRIPE_SECRET FAKESHOP_STRIPE_ACCOUNTS FAKESHOP_SHIP
SECRET_ARN=arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/fakeshop-stripe-AbCdEf
` + env + `
aws() {
 case "$1 $2" in
 "iam get-role") return 0;;
 "secretsmanager describe-secret") echo "$SECRET_ARN";;
 "iam put-role-policy")
  while [[ $# -gt 0 ]]; do
   if [[ "$1" == --policy-document ]]; then echo "POLICY $2"; return; fi
   shift
  done;;
 *) echo "unexpected deployment operation: $1 $2" >&2; return 1;;
 esac
}
` + extract("secret_settings") + "\n" + extract("role") + "\n" + extract("function_env") + `
role
echo "ENV $(function_env https://shop.example)"
`
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		return string(out), err
	}

	out, err := run("")
	if err != nil || strings.Contains(out, "secretsmanager") || !strings.Contains(out, `ENV {"Variables":{}}`) {
		t.Fatalf("no charge: %v\n%s", err, out)
	}
	out, err = run("export FAKESHOP_STRIPE_SECRET=demo/fakeshop-stripe FAKESHOP_STRIPE_ACCOUNTS=acct_test1")
	if err != nil {
		t.Fatalf("the charge: %v\n%s", err, out)
	}
	policy := regexp.MustCompile(`POLICY (.*)`).FindStringSubmatch(out)
	if policy == nil || strings.Count(policy[1], "secretsmanager:GetSecretValue") != 1 ||
		!strings.Contains(policy[1], `"Resource":"arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/fakeshop-stripe-AbCdEf"`) || regexp.MustCompile(`secret:[^"]*\*`).MatchString(policy[1]) {
		t.Fatalf("the shop's policy: %s", out)
	}
	if !strings.Contains(out, `"FAKESHOP_STRIPE_SECRET": "arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/fakeshop-stripe-AbCdEf"`) || !strings.Contains(out, `"FAKESHOP_STRIPE_ACCOUNTS": "acct_test1"`) {
		t.Fatalf("the shop's settings: %s", out)
	}
	for _, half := range []string{"export FAKESHOP_STRIPE_SECRET=demo/fakeshop-stripe", "export FAKESHOP_STRIPE_ACCOUNTS=acct_test1"} {
		out, err := run(half)
		if err == nil || strings.Contains(out, "POLICY") || !strings.Contains(out, "go together") {
			t.Fatalf("%s: %v\n%s", half, err, out)
		}
	}
	// A secret in another account or region is refused before any policy.
	for _, arn := range []string{"arn:aws:secretsmanager:eu-west-1:111111111111:secret:demo/fakeshop-stripe-AbCdEf", "arn:aws:secretsmanager:us-east-1:000000000000:secret:demo/fakeshop-stripe-AbCdEf"} {
		out, err := run("export FAKESHOP_STRIPE_SECRET=demo/fakeshop-stripe FAKESHOP_STRIPE_ACCOUNTS=acct_test1 SECRET_ARN=" + arn)
		if err == nil || strings.Contains(out, "POLICY") || !strings.Contains(out, "could not be resolved") {
			t.Fatalf("%s: %v\n%s", arn, err, out)
		}
	}
	// The platform's own Issuing goes through as its one explicit entry.
	out, err = run("export FAKESHOP_STRIPE_SECRET=demo/fakeshop-stripe FAKESHOP_STRIPE_ACCOUNTS=platform")
	if err != nil || !strings.Contains(out, `"FAKESHOP_STRIPE_ACCOUNTS": "platform"`) {
		t.Fatalf("the platform entry: %v\n%s", err, out)
	}
	// The delivery address goes to the shop as it's given, with the charge or
	// without it, and reads no secret.
	out, err = run("export FAKESHOP_SHIP='1 Rue de Test|75001|Paris'")
	if err != nil || strings.Contains(out, "secretsmanager") || !strings.Contains(out, `ENV {"Variables": {"FAKESHOP_SHIP": "1 Rue de Test|75001|Paris"}}`) {
		t.Fatalf("the address alone: %v\n%s", err, out)
	}
	out, err = run("export FAKESHOP_STRIPE_SECRET=demo/fakeshop-stripe FAKESHOP_STRIPE_ACCOUNTS=acct_test1 FAKESHOP_SHIP='1 Rue de Test|75001|Paris'")
	if err != nil || !strings.Contains(out, `"FAKESHOP_STRIPE_ACCOUNTS": "acct_test1"`) || !strings.Contains(out, `"FAKESHOP_SHIP": "1 Rue de Test|75001|Paris"`) {
		t.Fatalf("the address with the charge: %v\n%s", err, out)
	}
}
