package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The worker's TLS key, as deploy/browserworker/aws.sh makes it: made once
// into Secrets Manager through a private temporary folder, never in an aws
// call's arguments or the output; its pin (the SPKI SHA-256 of the
// certificate's key) is the secret's tag, read back without the key; and
// BROWSER_TLS_ROTATE=1 replaces it.
func TestTheWorkersTLSKeyIsMadeIntoSecretsManagerAndNeverPrinted(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is unavailable")
	}
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?ms)^workertls\(\) \{.*?^\}`).FindString(string(raw))
	pf := regexp.MustCompile(`(?ms)^pinfirst\(\) \{.*?^\}`).FindString(string(raw))
	if fn == "" || pf == "" {
		t.Fatal("function workertls or pinfirst missing")
	}
	oldPin := strings.Repeat("ab", 32)
	cfg, _ := json.Marshal(map[string]any{"Environment": map[string]any{"Variables": map[string]string{"PLANQUE_BROWSER_URL": "https://worker.planque.internal:8787", "PLANQUE_BROWSER_PIN": oldPin}}})
	run := func(exists, rotate bool) (log, out, secret string) {
		t.Helper()
		dir := t.TempDir()
		fake := "#!/usr/bin/env bash\necho \"$*\" >> \"$AWS_LOG\"\n" +
			"for a in \"$@\"; do case \"$a\" in file://*) cp \"${a#file://}\" \"$AWS_LOG.secret\" ;; esac; done\n" +
			"case \"$*\" in\n" +
			"  *get-function-configuration*) echo '" + string(cfg) + "' ;;\n"
		if exists {
			fake += "  *describe-secret*Tags*) echo " + strings.Repeat("ab", 32) + " ;;\n" +
				"  *describe-secret*) echo arn:aws:secretsmanager:eu-west-1:1:secret:planque/worker-tls-x ;;\n"
		} else {
			fake += "  *describe-secret*) echo 'ResourceNotFoundException' >&2; exit 254 ;;\n" +
				"  *create-secret*) echo arn:aws:secretsmanager:eu-west-1:1:secret:planque/worker-tls-x ;;\n"
		}
		fake += "esac\n"
		if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		logf := filepath.Join(dir, "log")
		script := strings.Join([]string{
			"set -euo pipefail",
			`REGION=eu-west-1 MODE=up NAME=planque NS=planque.internal FN=planque`,
			`aws() ( command aws --region "$REGION" --output text "$@" )`,
			`say() { echo "$*"; }; have() { echo "exists: $*"; }; step() { echo "$1"; return 0; }`,
			`TLS_ARN="" TLS_PIN=""`,
			pf, fn, "workertls", `echo "arn=$TLS_ARN pin=$TLS_PIN"`,
		}, "\n")
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "AWS_LOG="+logf, "TMPDIR="+dir)
		if rotate {
			cmd.Env = append(cmd.Env, "BROWSER_TLS_ROTATE=1")
		}
		o, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("workertls failed: %v\n%s", err, o)
		}
		b, _ := os.ReadFile(logf)
		s, _ := os.ReadFile(logf + ".secret")
		// The private temporary folder is gone.
		left, _ := filepath.Glob(filepath.Join(dir, "tmp.*"))
		if len(left) != 0 {
			t.Errorf("the key's temporary folder was left: %v", left)
		}
		return string(b), string(o), string(s)
	}
	check := func(log, out, secret string) string {
		t.Helper()
		var v struct {
			TLS string `json:"tls"`
		}
		if err := json.Unmarshal([]byte(secret), &v); err != nil {
			t.Fatalf("the secret isn't {\"tls\": <PEM>}: %d bytes", len(secret))
		}
		cert, err := tls.X509KeyPair([]byte(v.TLS), []byte(v.TLS))
		if err != nil {
			t.Fatalf("the secret's PEM isn't a certificate with its key: %v", err)
		}
		leaf, _ := x509.ParseCertificate(cert.Certificate[0])
		sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
		pin := hex.EncodeToString(sum[:])
		if !strings.Contains(out, "pin="+pin) || !strings.Contains(log, "Key=pin,Value="+pin) {
			t.Errorf("the pin isn't the key's SPKI SHA-256 %s:\n%s\n%s", pin, log, out)
		}
		keyBlock := v.TLS[strings.Index(v.TLS, "PRIVATE KEY-----"):]
		keyBody := strings.Split(keyBlock, "\n")[1]
		if strings.Contains(log+out, keyBody) || strings.Contains(log+out, "PRIVATE KEY") {
			t.Error("the private key is in an aws call's arguments or the output")
		}
		return pin
	}
	log, out, secret := run(false, false)
	if !strings.Contains(log, "create-secret --name planque/worker-tls --secret-string file://") {
		t.Fatalf("made: %s\n%s", log, out)
	}
	first := check(log, out, secret)

	log, out, _ = run(true, false)
	if strings.Contains(log, "create-secret") || strings.Contains(log, "put-secret-value") || strings.Contains(log, "get-secret-value") ||
		!strings.Contains(out, "exists: the worker's TLS key") || !strings.Contains(out, "pin="+strings.Repeat("ab", 32)) {
		t.Fatalf("kept, read by its tag only: %s\n%s", log, out)
	}

	log, out, secret = run(true, true)
	if !strings.Contains(log, "put-secret-value --secret-id planque/worker-tls") || !strings.Contains(log, "tag-resource --secret-id planque/worker-tls") {
		t.Fatalf("rotated: %s\n%s", log, out)
	}
	newPin := check(log, out, secret)
	if newPin == first {
		t.Error("the rotation kept the same key")
	}
	// planque holds the old pin and the new one before the secret holds the
	// new key: a task started after the write presents a key planque knows.
	pinned := strings.Index(log, `"PLANQUE_BROWSER_PIN": "`+oldPin+","+newPin+`"`)
	written := strings.Index(log, "put-secret-value")
	if pinned < 0 || pinned > written {
		t.Fatalf("planque didn't take the new pin before the secret's write: %s", log)
	}
}

// Before the worker rolls onto a new key, planque takes its pin beside the
// one it holds, when it already reaches the worker over TLS; over http, or
// with the pin already held, nothing changes.
func TestPlanqueTakesTheNewPinBeforeTheWorkerRolls(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?ms)^pinfirst\(\) \{.*?^\}`).FindString(string(raw))
	if fn == "" {
		t.Fatal("function pinfirst missing")
	}
	oldPin, newPin := strings.Repeat("aa", 32), strings.Repeat("bb", 32)
	run := func(url, held string) string {
		t.Helper()
		dir := t.TempDir()
		cfg, _ := json.Marshal(map[string]any{"Environment": map[string]any{"Variables": map[string]string{"PLANQUE_BROWSER_URL": url, "PLANQUE_BROWSER_PIN": held, "PLANQUE_BROWSER_KEY": "k"}}})
		fake := "#!/usr/bin/env bash\necho \"$*\" >> \"$AWS_LOG\"\ncase \"$*\" in\n  *get-function-configuration*) echo '" + string(cfg) + "' ;;\nesac\n"
		if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		logf := filepath.Join(dir, "log")
		script := strings.Join([]string{
			"set -euo pipefail",
			`REGION=eu-west-1 FN=planque TLS_PIN=` + newPin,
			`aws() ( command aws --region "$REGION" --output text "$@" )`,
			`step() { echo "$1"; return 0; }`,
			fn, "pinfirst",
		}, "\n")
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "AWS_LOG="+logf)
		if o, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("pinfirst failed: %v\n%s", err, o)
		}
		b, _ := os.ReadFile(logf)
		return string(b)
	}
	log := run("https://worker.planque.internal:8787", oldPin)
	if !strings.Contains(log, `"PLANQUE_BROWSER_PIN": "`+oldPin+","+newPin+`"`) {
		t.Fatalf("planque didn't take both pins first: %s", log)
	}
	for _, c := range [][2]string{{"http://worker.planque.internal:8787", ""}, {"https://worker.planque.internal:8787", newPin}} {
		if log := run(c[0], c[1]); strings.Contains(log, "update-function-configuration") {
			t.Errorf("%v: planque was changed: %s", c, log)
		}
	}
}
