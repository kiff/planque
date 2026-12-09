package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// deploy/aws.sh hand-key makes the hand-note key once, ECC P-256 for signing
// only, with a policy under which planque's role alone signs: the account's
// administrators administer it and never sign. It prints the public half as
// kiff/agents pins it, and makes nothing without planque's role, or for a fake.
func TestTheHandKeyIsSignedWithByPlanquesRoleAlone(t *testing.T) {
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
	run := func(setup string) (string, error) {
		script := `set -euo pipefail
REGION=eu-west-1 ACCOUNT=000000000000 ROLE=demo-lambda FAKE="" HAND_ALIAS=alias/demo-hand-notes
made=$(mktemp -u)
trap 'rm -f "$made"' EXIT
aws() {
 case "$1 $2" in
 "iam get-role")
  [[ -n "${no_role:-}" ]] && { echo "An error occurred (NoSuchEntity)" >&2; return 1; }
  case "$*" in *Role.Arn*) echo arn:aws:iam::000000000000:role/demo-lambda;; *) echo demo-lambda;; esac;;
 "kms describe-key") [[ ! -e "$made" && -z "${had_key:-}" ]] && { echo "An error occurred (NotFoundException)" >&2; return 1; }; echo 1234abcd-hand;;
 "kms create-key") echo "CREATE $*" >&2; : >"$made"; echo 1234abcd-hand;;
 "kms create-alias") echo "ALIAS $*" >&2;;
 "kms put-key-policy")
  while [[ $# -gt 0 ]]; do
   if [[ "$1" == --policy ]]; then echo "POLICY $2" >&2; return; fi
   shift
  done
  return 1;;
 "kms get-public-key") echo "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEBNzCZc0R6NX53aF2/I5TP5M5gH3j7cVHBcNfB7Z2H218oszSqOzC+/HQ+OKr60bFTKjL5nt49bh7k3E+PZW4sg==";;
 *) echo "unexpected deployment operation: $*" >&2; return 1;;
 esac
}
` + setup + "\n" + extract("handkey") + "\n" + extract("handkeypolicy") + "\n" + extract("hand_key") + "\nhand_key\n"
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		return string(out), err
	}

	out, err := run("")
	if err != nil {
		t.Fatalf("hand-key failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "--key-spec ECC_NIST_P256") || !strings.Contains(out, "--key-usage SIGN_VERIFY") {
		t.Fatalf("the key isn't P-256 for signing only:\n%s", out)
	}
	if !strings.Contains(out, "ALIAS kms create-alias --alias-name alias/demo-hand-notes --target-key-id 1234abcd-hand") {
		t.Fatalf("the key has no alias of its own:\n%s", out)
	}
	// The public half as kiff/agents pins it: base64url, no padding.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if last := lines[len(lines)-1]; last != "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEBNzCZc0R6NX53aF2_I5TP5M5gH3j7cVHBcNfB7Z2H218oszSqOzC-_HQ-OKr60bFTKjL5nt49bh7k3E-PZW4sg" {
		t.Fatalf("the public half printed: %q", last)
	}
	var policy struct {
		Statement []struct {
			Sid       string
			Effect    string
			Principal struct{ AWS string }
			Action    []string
			Resource  string
		}
	}
	m := regexp.MustCompile(`(?m)^POLICY (.*)$`).FindStringSubmatch(out)
	if m == nil || json.Unmarshal([]byte(m[1]), &policy) != nil {
		t.Fatalf("no key policy written:\n%s", out)
	}
	if len(policy.Statement) != 2 {
		t.Fatalf("%d statements", len(policy.Statement))
	}
	signers := 0
	for _, st := range policy.Statement {
		if st.Effect != "Allow" || st.Resource != "*" {
			t.Fatalf("statement %s: %+v", st.Sid, st)
		}
		for _, a := range st.Action {
			if strings.Contains(a, "*") {
				t.Fatalf("%s holds a wildcard: %s", st.Principal.AWS, a)
			}
		}
		switch st.Principal.AWS {
		case "arn:aws:iam::000000000000:root":
			for _, a := range st.Action {
				switch a {
				case "kms:Sign", "kms:Verify", "kms:GetPublicKey", "kms:CreateGrant", "kms:Encrypt", "kms:Decrypt", "kms:GenerateDataKey", "kms:ReEncryptFrom", "kms:ReEncryptTo":
					t.Fatalf("the account's administrators may %s", a)
				}
			}
		case "arn:aws:iam::000000000000:role/demo-lambda":
			if strings.Join(st.Action, ",") != "kms:Sign,kms:GetPublicKey" {
				t.Fatalf("planque's role holds %v", st.Action)
			}
			signers++
		default:
			t.Fatalf("an unexpected principal: %s", st.Principal.AWS)
		}
	}
	if signers != 1 {
		t.Fatalf("%d signers", signers)
	}

	// Run again: the key is kept, not made twice; its policy is put again.
	if out, err := run("had_key=1"); err != nil || strings.Contains(out, "CREATE") || !strings.Contains(out, "POLICY ") {
		t.Fatalf("a second hand-key: %v\n%s", err, out)
	}
	// Without planque's role, or for a fake, nothing is made.
	for _, setup := range []string{"no_role=1", "FAKE=kiff"} {
		out, err := run(setup)
		if err == nil || strings.Contains(out, "CREATE") || strings.Contains(out, "POLICY ") {
			t.Fatalf("%s: a key was made: %v\n%s", setup, err, out)
		}
	}
}
