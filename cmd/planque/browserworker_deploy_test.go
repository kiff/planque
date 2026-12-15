package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fakeAWS is an aws command that logs each call, one line of arguments, and
// answers the reads the worker deploy's network functions make: the ACL has
// every listed entry plus a stale one each way, and each security group
// has its listed rules plus a stale one. Authorising a rule that's there
// already answers as AWS does, InvalidPermission.Duplicate.
const fakeAWS = `#!/usr/bin/env bash
echo "$*" >> "$AWS_LOG"
case "$*" in
  *describe-network-acls*Egress==?true?*) echo "100	110	120	130	140	150	160	200	300" ;;
  *describe-network-acls*Egress==?false?*) echo "50	100	110" ;;
  *describe-network-acls*association.subnet-id*) echo "aclassoc-1" ;;
  *describe-security-group-rules*sg-worker*) cat <<'J'
{"SecurityGroupRules":[
 {"SecurityGroupRuleId":"sgr-w-in","IsEgress":false,"IpProtocol":"tcp","FromPort":8787,"ToPort":8787,"ReferencedGroupInfo":{"GroupId":"sg-planque"}},
 {"SecurityGroupRuleId":"sgr-w-out","IsEgress":true,"IpProtocol":"tcp","FromPort":443,"ToPort":443,"CidrIpv4":"0.0.0.0/0"},
 {"SecurityGroupRuleId":"sgr-w-all","IsEgress":true,"IpProtocol":"-1","FromPort":-1,"ToPort":-1,"CidrIpv4":"0.0.0.0/0"}]}
J
  ;;
  *describe-security-group-rules*sg-planque*) cat <<'J'
{"SecurityGroupRules":[
 {"SecurityGroupRuleId":"sgr-p-out","IsEgress":true,"IpProtocol":"tcp","FromPort":443,"ToPort":443,"CidrIpv4":"0.0.0.0/0"},
 {"SecurityGroupRuleId":"sgr-p-w","IsEgress":true,"IpProtocol":"tcp","FromPort":8787,"ToPort":8787,"ReferencedGroupInfo":{"GroupId":"sg-worker"}},
 {"SecurityGroupRuleId":"sgr-p-in","IsEgress":false,"IpProtocol":"tcp","FromPort":22,"ToPort":22,"CidrIpv4":"0.0.0.0/0"}]}
J
  ;;
  *authorize-security-group-*) echo "An error occurred (InvalidPermission.Duplicate) when calling the operation: the rule already exists" >&2; exit 254 ;;
esac
`

// runNetwork runs the worker deploy's acl and groups functions, as written
// in deploy/browserworker/aws.sh, against fakeAWS, and returns its log.
func runNetwork(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	fn := func(name string) string {
		v := regexp.MustCompile(`(?ms)^` + name + `\(\) \{.*?^\}`).FindString(string(raw))
		if v == "" {
			t.Fatalf("function %s missing", name)
		}
		return v
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(fakeAWS), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "log")
	script := strings.Join([]string{
		"set -euo pipefail",
		`REGION=eu-west-1 MODE=up W=planque-browser VPC=vpc-1 CIDR=10.42.0.0/16 PORT=8787 PRIV_A=subnet-a PRIV_B=subnet-b`,
		`aws() ( command aws --region "$REGION" --output text "$@" )`,
		`say() { :; }; have() { :; }; step() { return 0; }; nametag() { echo tags; }`,
		`tagged() { case "$1:$2" in network-acl:*) echo acl-1 ;; security-group:*-worker) echo sg-worker ;; security-group:*-planque) echo sg-planque ;; esac; }`,
		fn("acl"), fn("groups"), fn("stale_rules"),
		"acl", "groups",
	}, "\n")
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "AWS_LOG="+log)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the network functions failed: %v\n%s", err, out)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// A worker roll resets the private subnets' network ACL and both security
// groups. planque's Lambda runs in those subnets with one of those groups,
// so the reset must never pass through an empty list: every listed entry is
// set in place (replaced, or created when it's new) before anything is
// deleted, only what isn't listed is deleted, and the same for the groups'
// rules, added before any is revoked. A roll that emptied them first cut
// planque's route to DynamoDB for half a minute.
func TestAWorkerRollNeverEmptiesPlanquesNetwork(t *testing.T) {
	calls := runNetwork(t)
	index := func(match func(string) bool) (first, last int) {
		first, last = -1, -1
		for i, c := range calls {
			if match(c) {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
		return
	}
	has := func(c string, parts ...string) bool {
		for _, p := range parts {
			if !strings.Contains(c, p) {
				return false
			}
		}
		return true
	}

	// The ACL: listed numbers replaced in place, a new one created, only the
	// stale ones (egress 300, ingress 50) deleted, and after every set.
	listedEgress := []string{"100", "110", "120", "130", "140", "150", "160", "200"}
	for _, n := range listedEgress {
		if _, last := index(func(c string) bool {
			return has(c, "replace-network-acl-entry", "--egress", "--rule-number "+n+" ")
		}); last < 0 {
			t.Errorf("egress %s isn't replaced in place", n)
		}
	}
	for _, n := range []string{"100", "110"} {
		if _, last := index(func(c string) bool {
			return has(c, "replace-network-acl-entry", "--ingress", "--rule-number "+n+" ")
		}); last < 0 {
			t.Errorf("ingress %s isn't replaced in place", n)
		}
	}
	if first, _ := index(func(c string) bool { return has(c, "create-network-acl-entry") }); first >= 0 {
		t.Errorf("an entry that exists is created again: %s", calls[first])
	}
	_, lastSet := index(func(c string) bool {
		return has(c, "replace-network-acl-entry") || has(c, "create-network-acl-entry")
	})
	var deleted []string
	for i, c := range calls {
		if !has(c, "delete-network-acl-entry") {
			continue
		}
		if i < lastSet {
			t.Errorf("an entry is deleted before every listed one is set: %s", c)
		}
		deleted = append(deleted, c)
	}
	if len(deleted) != 2 || !has(deleted[0], "--rule-number 300", "--egress") || !has(deleted[1], "--rule-number 50", "--ingress") {
		t.Errorf("deleted %q, want only egress 300 and ingress 50", deleted)
	}

	// The groups: every listed rule authorised (a duplicate is fine) before
	// any revoke, and only the stale rules revoked.
	_, lastAllow := index(func(c string) bool { return has(c, "authorize-security-group-") })
	firstRevoke, _ := index(func(c string) bool { return has(c, "revoke-security-group-") })
	if lastAllow < 0 || firstRevoke < 0 {
		t.Fatalf("no authorise or no revoke in %q", calls)
	}
	if firstRevoke < lastAllow {
		t.Errorf("a rule is revoked before every listed one is added: %s", calls[firstRevoke])
	}
	var revoked []string
	for _, c := range calls {
		if has(c, "revoke-security-group-") {
			revoked = append(revoked, c)
		}
	}
	want := []string{"revoke-security-group-egress --group-id sg-worker --security-group-rule-ids sgr-w-all",
		"revoke-security-group-ingress --group-id sg-planque --security-group-rule-ids sgr-p-in"}
	if len(revoked) != len(want) {
		t.Fatalf("revoked %q, want %q", revoked, want)
	}
	for i := range want {
		if !strings.Contains(revoked[i], want[i]) {
			t.Errorf("revoke %d: %q, want %q", i, revoked[i], want[i])
		}
	}
	for _, c := range revoked {
		for _, listed := range []string{"sgr-w-in", "sgr-w-out", "sgr-p-out", "sgr-p-w"} {
			if strings.Contains(c, listed) {
				t.Errorf("a listed rule is revoked: %s", c)
			}
		}
	}
}

// The agent's key (Web Bot Auth) is made once, into Secrets Manager, only
// with PLANQUE_AGENT_ORIGIN set; it never appears in an aws call's arguments
// or the script's output, and the task definition carries only its ARN.
func TestTheAgentsKeyIsMadeOnceIntoSecretsManagerAndNeverPrinted(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?ms)^agent\(\) \{.*?^\}`).FindString(string(raw))
	if fn == "" {
		t.Fatal("function agent missing")
	}
	tasks := "1"
	run := func(origin string, exists bool) (log, out string) {
		t.Helper()
		dir := t.TempDir()
		fake := "#!/usr/bin/env bash\necho \"$*\" >> \"$AWS_LOG\"\ncase \"$*\" in\n" +
			"  *get-function-configuration*) echo '{}' ;;\n"
		if exists {
			fake += "  *describe-secret*) echo arn:aws:secretsmanager:eu-west-1:1:secret:planque/agent-keys-x ;;\n"
		} else {
			fake += "  *describe-secret*) echo 'ResourceNotFoundException' >&2; exit 254 ;;\n" +
				"  *create-secret*) cat > \"$AWS_LOG.stdin\"; echo arn:aws:secretsmanager:eu-west-1:1:secret:planque/agent-keys-x ;;\n"
		}
		fake += "  *get-secret-value*) echo AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8 ;;\nesac\n"
		if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		logf := filepath.Join(dir, "log")
		script := strings.Join([]string{
			"set -euo pipefail",
			`REGION=eu-west-1 MODE=up NAME=planque FN=planque`,
			`aws() ( command aws --region "$REGION" --output text "$@" )`,
			`say() { echo "$*"; }; have() { echo "exists: $*"; }; step() { echo "$1"; return 0; }`,
			`AGENT_ORIGIN="" AGENT_ARN="" TASKS=${TASKS:-1}`,
			fn, "agent", `echo "arn=$AGENT_ARN origin=$AGENT_ORIGIN"`,
		}, "\n")
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "AWS_LOG="+logf, "PLANQUE_AGENT_ORIGIN="+origin, "TASKS="+tasks)
		o, err := cmd.CombinedOutput()
		if tasks != "1" && origin == "" {
			if err == nil || !strings.Contains(string(o), "BROWSER_TASKS="+tasks+" needs the agent's identity") {
				t.Fatalf("two tasks without the agent's identity weren't refused: %v\n%s", err, o)
			}
			return "", string(o)
		}
		if err != nil {
			t.Fatalf("agent failed: %v\n%s", err, o)
		}
		b, _ := os.ReadFile(logf)
		if in, err := os.ReadFile(logf + ".stdin"); err == nil {
			m := regexp.MustCompile(`^\{"keys": "([A-Za-z0-9_-]{43})"\}\n$`).FindSubmatch(in)
			if m == nil {
				t.Errorf("the secret made isn't {\"keys\": <a 32-byte seed in base64url>}: %d bytes", len(in))
			} else if strings.Contains(string(b)+string(o), string(m[1])) {
				t.Error("the key made is in an aws call's arguments or the output")
			}
		}
		return string(b), string(o)
	}
	log, out := run("", false)
	if strings.Contains(log, "secretsmanager") || !strings.Contains(out, "arn= origin=") {
		t.Fatalf("no origin: %s\n%s", log, out)
	}
	// Two tasks without the agent: the worker would keep no pace to hand on,
	// so every host would count lost. Refused before anything is made.
	for _, tasks = range []string{"2", "5"} {
		run("", false)
	}
	tasks = "1"
	log, out = run("https://agent.example", false)
	if !strings.Contains(log, "create-secret --name planque/agent-keys --secret-string file:///dev/stdin") || !strings.Contains(out, "arn=arn:aws:secretsmanager") || strings.Contains(log, "get-secret-value") {
		t.Fatalf("made: %s\n%s", log, out)
	}
	log, out = run("https://agent.example", true)
	if strings.Contains(log, "create-secret") || !strings.Contains(out, "exists: the agent's key") {
		t.Fatalf("kept: %s\n%s", log, out)
	}
	if strings.Contains(log, "get-secret-value") {
		t.Fatal("the script read the agent's key back")
	}
}

// planque reads the agent's key by reference: the worker deploy gives its
// function PLANQUE_AGENT_KEYS_SECRET (the secret's ARN) and the right to read
// that one secret, never the key, and takes away a PLANQUE_AGENT_KEYS left in
// its environment.
func TestPlanquesFunctionNeverHoldsTheAgentsKey(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?ms)^planque\(\) \{.*?^\}`).FindString(string(raw))
	dir := t.TempDir()
	fake := "#!/usr/bin/env bash\necho \"$*\" >> \"$AWS_LOG\"\ncase \"$*\" in\n" +
		`  *get-function-configuration*) echo '{"Environment":{"Variables":{"PLANQUE_TABLE":"t","PLANQUE_AGENT_KEYS":"c3RhbGUtc2VlZC12YWx1ZS1sZWZ0LWJlaGluZA"}}}' ;;` + "\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	logf := filepath.Join(dir, "log")
	script := strings.Join([]string{
		"set -euo pipefail",
		`REGION=eu-west-1 W=planque-browser FN=planque LAMBDA_ROLE=planque-lambda NS=planque.internal PORT=8787 PRIV_A=a PRIV_B=b SG_P=sg KEY=browserkey`,
		`AGENT_ORIGIN=https://agent.example AGENT_ARN=arn:aws:secretsmanager:eu-west-1:1:secret:planque/agent-keys-x TLS_PIN=abababababababababababababababababababababababababababababababab`,
		`aws() ( command aws --region "$REGION" --output text "$@" )`,
		`step() { return 0; }`, fn, "planque",
	}, "\n")
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "AWS_LOG="+logf)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("planque() failed: %v\n%s", err, out)
	}
	b, _ := os.ReadFile(logf)
	log := string(b)
	var update string
	for _, l := range strings.Split(log, "\n") {
		if strings.Contains(l, "update-function-configuration") {
			update = l
		}
	}
	if !strings.Contains(update, `"PLANQUE_AGENT_KEYS_SECRET": "arn:aws:secretsmanager:eu-west-1:1:secret:planque/agent-keys-x"`) || !strings.Contains(update, `"PLANQUE_AGENT_ORIGIN": "https://agent.example"`) {
		t.Fatalf("the function's environment: %s", update)
	}
	if strings.Contains(update, `"PLANQUE_AGENT_KEYS"`) || strings.Contains(update, "c3RhbGUtc2VlZC12YWx1ZS1sZWZ0LWJlaGluZA") {
		t.Fatalf("a key reached the function's environment: %s", update)
	}
	if !strings.Contains(log, "put-role-policy --role-name planque-lambda --policy-name agent-keys") || !strings.Contains(log, `"Action":"secretsmanager:GetSecretValue","Resource":"arn:aws:secretsmanager:eu-west-1:1:secret:planque/agent-keys-x"`) {
		t.Fatalf("the read grant: %s", log)
	}
	// deploy/aws.sh carries the reference, never a key setting.
	main, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(main), `"PLANQUE_AGENT_KEYS"`) {
		t.Fatal("deploy/aws.sh names PLANQUE_AGENT_KEYS")
	}
}

// The worker's image names its commit, so it's built only from a clean
// tree: a change not committed, or an untracked file, stops the build
// before anything is pushed; a clean tree builds with that commit.
func TestTheWorkerImageIsBuiltFromACleanTreeOnly(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?ms)^image\(\) \{.*?^\}`).FindString(string(raw))
	if fn == "" {
		t.Fatal("function image missing")
	}
	run := func(dirty func(root string)) (log, out string, err error) {
		t.Helper()
		dir, root := t.TempDir(), t.TempDir()
		git := func(args ...string) {
			c := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
			if o, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, o)
			}
		}
		git("init", "-q")
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-q", "-m", "x")
		if dirty != nil {
			dirty(root)
		}
		fake := "#!/usr/bin/env bash\necho \"$(basename \"$0\") $*\" >> \"$AWS_LOG\"\ncase \"$*\" in\n" +
			"  *describe-images*) exit 254 ;;\n  *get-login-password*) echo pw ;;\n  login*) cat >/dev/null ;;\nesac\n"
		for _, name := range []string{"aws", "docker"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		logf := filepath.Join(dir, "log")
		script := strings.Join([]string{
			"set -euo pipefail",
			`REGION=eu-west-1 ACCOUNT=000000000000 W=planque-browser ROOT=` + root,
			`aws() ( command aws --region "$REGION" --output text "$@" )`,
			`say() { :; }; have() { :; }; step() { return 0; }`,
			fn, "image",
		}, "\n")
		cmd := exec.Command("bash", "-c", script)
		// The local build, by choice: the press otherwise takes the image built on AWS (the next test).
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "AWS_LOG="+logf, "PLANQUE_LOCAL_BUILD=1")
		o, err := cmd.CombinedOutput()
		b, _ := os.ReadFile(logf)
		return string(b), string(o), err
	}
	log, out, err := run(nil)
	if err != nil || !regexp.MustCompile(`docker buildx build .*--build-arg COMMIT=[0-9a-f]{40} .*--push`).MatchString(log) {
		t.Fatalf("a clean tree: %v\n%s\n%s", err, out, log)
	}
	for what, dirty := range map[string]func(string){
		"a changed file": func(root string) {
			_ = os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n// x\n"), 0o644)
		},
		"an untracked file": func(root string) { _ = os.WriteFile(filepath.Join(root, "extra.go"), []byte("package main\n"), 0o644) },
	} {
		log, out, err := run(dirty)
		if err == nil || strings.Contains(log, "docker") || strings.Contains(log, "get-login-password") || !strings.Contains(out, "commit them") {
			t.Fatalf("%s: %v\n%s\n%s", what, err, out, log)
		}
	}
}

// By default the press builds nothing: it takes the worker's image built on AWS
// from this exact commit, by digest, once deploy/planque-images' verify has
// checked its build. A tree with changes the commit doesn't hold, and a commit
// with no checked build, are refused before anything is read or pushed.
func TestTheWorkerImageIsTheOneBuiltOnAWSByDigest(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?ms)^image\(\) \{.*?^\}`).FindString(string(raw))
	if fn == "" {
		t.Fatal("function image missing")
	}
	const digest = "000000000000.dkr.ecr.eu-west-1.amazonaws.com/planque-browser@sha256:" +
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	run := func(verify string, dirty bool) (log, out string, err error) {
		t.Helper()
		dir, root := t.TempDir(), t.TempDir()
		git := func(args ...string) {
			c := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
			if o, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, o)
			}
		}
		git("init", "-q")
		// A stand-in for deploy/planque-images/aws.sh: it logs what it's asked and answers verify as given.
		if err := os.MkdirAll(filepath.Join(root, "deploy", "planque-images"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "deploy", "planque-images", "aws.sh"),
			[]byte("echo \"images $*\" >> \"$AWS_LOG\"\n"+verify+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-q", "-m", "x")
		if dirty {
			_ = os.WriteFile(filepath.Join(root, "extra.go"), []byte("package main\n"), 0o644)
		}
		fake := "#!/usr/bin/env bash\necho \"$(basename \"$0\") $*\" >> \"$AWS_LOG\"\n"
		for _, name := range []string{"aws", "docker"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		logf := filepath.Join(dir, "log")
		script := strings.Join([]string{
			"set -euo pipefail",
			`REGION=eu-west-1 ACCOUNT=000000000000 W=planque-browser ROOT=` + root,
			`aws() ( command aws --region "$REGION" --output text "$@" )`,
			`say() { :; }; have() { echo "have $*"; }; step() { return 0; }`,
			fn, "image", `echo "IMAGE=$IMAGE"`,
		}, "\n")
		cmd := exec.Command("bash", "-c", script)
		env := []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "AWS_LOG=" + logf}
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "PLANQUE_LOCAL_BUILD=") && !strings.HasPrefix(kv, "BROWSER_IMAGE_TAG=") && !strings.HasPrefix(kv, "PATH=") {
				env = append(env, kv)
			}
		}
		cmd.Env = env
		o, err := cmd.CombinedOutput()
		b, _ := os.ReadFile(logf)
		return string(b), string(o), err
	}

	// Checked: the image is the build's digest, and nothing is built or pushed.
	log, out, err := run(`[ "$1" = verify ] && echo "browser `+digest+` chromium=156.0.8078.114 build=planque-images:1"`, false)
	if err != nil || !strings.Contains(out, "IMAGE="+digest) || !regexp.MustCompile(`images verify [0-9a-f]{40}\b`).MatchString(log) ||
		strings.Contains(log, "docker") || strings.Contains(log, "get-login-password") {
		t.Fatalf("a checked build: %v\n%s\n%s", err, out, log)
	}
	// No checked build of the commit (verify refuses, or names no worker image): refused, nothing built.
	for what, verify := range map[string]string{
		"verify refuses":  `echo "no build of planque-images yet" >&2; exit 1`,
		"no worker image": `echo "pay-task x chromium=1 build=b"`,
	} {
		log, out, err := run(verify, false)
		if err == nil || strings.Contains(out, "IMAGE=") || strings.Contains(log, "docker") || !strings.Contains(out, "no checked image of") {
			t.Fatalf("%s: %v\n%s\n%s", what, err, out, log)
		}
	}
	// A tree with changes: refused before verify is asked.
	log, out, err = run(`echo "browser `+digest+` chromium=1 build=b"`, true)
	if err == nil || strings.Contains(log, "images verify") || strings.Contains(out, "IMAGE=") || !strings.Contains(out, "changes that aren't in") {
		t.Fatalf("a tree with changes: %v\n%s\n%s", err, out, log)
	}
}

// The worker's task count is 0 to 10: more than one only with planque's
// warm browser on (each session leases its sites and keeps its hosts'
// spacing in planque's store), and more than 10 waits for planque to set
// the count itself.
func TestTheWorkersTaskCountIsCappedAndNeedsTheWarmBrowser(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	cap := regexp.MustCompile(`(?ms)^TASKS=\$\{BROWSER_TASKS:-1\}$.*?^W=`).FindString(string(raw))
	warm := regexp.MustCompile(`(?ms)^if \[\[ "\$TASKS" -ge 2 \]\]; then$.*?^fi$`).FindString(string(raw))
	if cap == "" || warm == "" {
		t.Fatal("the task count's checks are missing")
	}
	run := func(tasks, warmOn string) (string, error) {
		t.Helper()
		dir := t.TempDir()
		fake := "#!/usr/bin/env bash\necho " + warmOn + "\n"
		if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		script := strings.Join([]string{"set -euo pipefail", `REGION=eu-west-1 FN=planque NAME=planque`, strings.TrimSuffix(cap, "W="), warm, `echo "ok $TASKS"`}, "\n")
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "BROWSER_TASKS="+tasks)
		o, err := cmd.CombinedOutput()
		return string(o), err
	}
	for _, tasks := range []string{"0", "1", "2", "5", "10"} {
		if out, err := run(tasks, "on"); err != nil || !strings.Contains(out, "ok "+tasks) {
			t.Errorf("%s tasks with the warm browser on: %v %s", tasks, err, out)
		}
	}
	for _, tasks := range []string{"11", "100", "-1", "two", "2 ", ""} {
		if out, err := run(tasks, "on"); err == nil && tasks != "" {
			t.Errorf("%q tasks taken: %s", tasks, out)
		}
	}
	for _, tasks := range []string{"2", "10"} {
		if out, err := run(tasks, "off"); err == nil || !strings.Contains(out, "needs planque's warm browser on") {
			t.Errorf("%s tasks with the warm browser off: %v %s", tasks, err, out)
		}
	}
	if out, err := run("1", "off"); err != nil {
		t.Errorf("one task with the warm browser off: %v %s", err, out)
	}
}

// planque refuses an http browser worker at start, so the worker deploy never
// gives it one: with no TLS pin (no worker key yet), planque() refuses and
// changes nothing on planque's function.
func TestPlanqueGetsNoHTTPWorkerAddress(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?ms)^planque\(\) \{.*?^\}`).FindString(string(raw))
	if strings.Contains(fn, "http://") {
		t.Fatal("planque() still writes an http:// worker address")
	}
	dir := t.TempDir()
	fake := "#!/usr/bin/env bash\necho \"$*\" >> \"$AWS_LOG\"\ncase \"$*\" in\n" +
		`  *get-function-configuration*) echo '{"Environment":{"Variables":{"PLANQUE_TABLE":"t"}}}' ;;` + "\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	logf := filepath.Join(dir, "log")
	script := strings.Join([]string{
		"set -euo pipefail",
		`REGION=eu-west-1 W=planque-browser FN=planque LAMBDA_ROLE=planque-lambda NS=planque.internal PORT=8787 PRIV_A=a PRIV_B=b SG_P=sg KEY=browserkey TLS_PIN=`,
		`AGENT_ORIGIN="" AGENT_ARN=""`,
		`aws() ( command aws --region "$REGION" --output text "$@" )`,
		`step() { return 0; }`, fn, "planque",
	}, "\n")
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "AWS_LOG="+logf)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("planque() with no TLS pin succeeded:\n%s", out)
	}
	if !strings.Contains(string(out), "refuses an http worker") {
		t.Errorf("the refusal should say why: %s", out)
	}
	b, _ := os.ReadFile(logf)
	if strings.Contains(string(b), "update-function-configuration") || strings.Contains(string(b), "attach-role-policy") {
		t.Errorf("planque() changed planque's function with no TLS pin:\n%s", b)
	}
}
