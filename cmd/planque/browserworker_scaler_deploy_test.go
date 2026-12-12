package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// workerScript is deploy/browserworker/aws.sh, and fn the text of one of
// its functions or a variable's assignment.
func workerScript(t *testing.T) (fn func(name string) string) {
	t.Helper()
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	return func(name string) string {
		v := regexp.MustCompile(`(?ms)^` + name + `\(\) \{.*?^\}`).FindString(string(raw))
		if v == "" {
			v = regexp.MustCompile(`(?ms)^` + name + `='.*?'$`).FindString(string(raw))
		}
		if v == "" {
			t.Fatalf("%s missing from the worker deploy", name)
		}
		return v
	}
}

const scalerVars = `REGION=eu-west-1 ACCOUNT=111122223333 W=planque-browser TABLE=planque SCALER=planque-browser-scaler LAMBDA_ROLE=planque-lambda EXEC_ROLE=planque-browser-exec`

// policyOf runs one of the deploy's policy functions and parses it.
func policyOf(t *testing.T, fn func(string) string, name string) (string, []map[string]any) {
	t.Helper()
	out, err := exec.Command("bash", "-c", "set -euo pipefail\n"+scalerVars+"\n"+fn(name)+"\n"+name).Output()
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var p struct {
		Statement []map[string]any
	}
	if err := json.Unmarshal(out, &p); err != nil || len(p.Statement) == 0 {
		t.Fatalf("%s isn't a policy: %v\n%s", name, err, out)
	}
	return string(out), p.Statement
}

func actionsOf(st map[string]any) []string {
	switch a := st["Action"].(type) {
	case string:
		return []string{a}
	case []any:
		var out []string
		for _, x := range a {
			out = append(out, x.(string))
		}
		return out
	}
	return nil
}

// The setter's role holds the only ECS actions on the worker: the count on
// its one service, protection on its tasks and finding one, each on the
// worker's cluster alone; and of planque's table, GetItem on the task
// records' partition alone. Nothing else: no PassRole, no wildcard action,
// no resource past the worker's cluster.
func TestTheSettersRoleIsTheWorkersCountAndNothingMore(t *testing.T) {
	_, sts := policyOf(t, workerScript(t), "scaler_policy")
	var all []string
	for _, st := range sts {
		if st["Effect"] != "Allow" {
			t.Fatalf("a statement that isn't Allow: %v", st)
		}
		acts := actionsOf(st)
		all = append(all, acts...)
		res, _ := st["Resource"].(string)
		switch {
		case slices.Contains(acts, "ecs:ListTasks"):
			// ListTasks takes no task resource: it's held to the cluster by its condition.
			cond, _ := st["Condition"].(map[string]any)["ArnEquals"].(map[string]any)
			if len(acts) != 1 || res != "*" || cond["ecs:cluster"] != "arn:aws:ecs:eu-west-1:111122223333:cluster/planque-browser" {
				t.Errorf("ListTasks isn't held to the worker's cluster: %v", st)
			}
		case strings.HasPrefix(acts[0], "ecs:"):
			if res != "arn:aws:ecs:eu-west-1:111122223333:service/planque-browser/worker" && res != "arn:aws:ecs:eu-west-1:111122223333:task/planque-browser/*" {
				t.Errorf("an ECS action past the worker's service and tasks: %v", st)
			}
		case acts[0] == "dynamodb:GetItem":
			cond, _ := st["Condition"].(map[string]any)["ForAllValues:StringEquals"].(map[string]any)
			keys, _ := cond["dynamodb:LeadingKeys"].([]any)
			if len(acts) != 1 || res != "arn:aws:dynamodb:eu-west-1:111122223333:table/planque" || len(keys) != 1 || keys[0] != "BROWSERTASK" {
				t.Errorf("the table isn't held to the task records: %v", st)
			}
		case strings.HasPrefix(acts[0], "logs:"):
			if !strings.HasPrefix(res, "arn:aws:logs:eu-west-1:111122223333:log-group:/aws/lambda/planque-browser-scaler:") {
				t.Errorf("logs past the setter's own: %v", st)
			}
		default:
			t.Errorf("a statement of another kind: %v", st)
		}
		if res == "*" && !slices.Equal(acts, []string{"ecs:ListTasks"}) {
			t.Errorf("a wildcard resource: %v", st)
		}
	}
	slices.Sort(all)
	want := []string{"dynamodb:GetItem", "ecs:DescribeServices", "ecs:DescribeTasks", "ecs:ListTasks", "ecs:UpdateService", "ecs:UpdateTaskProtection", "logs:CreateLogStream", "logs:PutLogEvents"}
	if !slices.Equal(all, want) {
		t.Errorf("the setter's actions: %v, want %v", all, want)
	}
}

// planque may reach the setter only through its AWS_IAM URL: not invoke it
// directly, which would let it send the alarm's own event, and nothing
// else of Lambda.
func TestPlanqueMayOnlyCallTheSettersURL(t *testing.T) {
	_, sts := policyOf(t, workerScript(t), "invoke_policy")
	fn := "arn:aws:lambda:eu-west-1:111122223333:function:planque-browser-scaler"
	if len(sts) != 2 {
		t.Fatalf("want 2 statements: %v", sts)
	}
	for _, st := range sts {
		cond, _ := st["Condition"].(map[string]any)
		switch actionsOf(st)[0] {
		case "lambda:InvokeFunctionUrl":
			c, _ := cond["StringEquals"].(map[string]any)
			if c["lambda:FunctionUrlAuthType"] != "AWS_IAM" {
				t.Errorf("the URL grant isn't held to AWS_IAM: %v", st)
			}
		case "lambda:InvokeFunction":
			c, _ := cond["Bool"].(map[string]any)
			if c["lambda:InvokedViaFunctionUrl"] != "true" {
				t.Errorf("planque may invoke the setter directly: %v", st)
			}
		default:
			t.Errorf("another action: %v", st)
		}
		if len(actionsOf(st)) != 1 || st["Resource"] != fn || st["Effect"] != "Allow" {
			t.Errorf("past the setter: %v", st)
		}
	}
}

// The read-back compares policies as policies: as sent, or as IAM may hand
// it back (keys reordered, statements reversed, Sids, lone values as
// lists), is the same; a widened action, a statement more, the records'
// condition dropped, a wildcard resource, another account, or nothing at
// all differs, and the run stops.
func TestTheDeployReadsEachPolicyBack(t *testing.T) {
	fn := workerScript(t)
	same := regexp.MustCompile(`(?s)^POLICY_SAME='(.*)'$`).FindStringSubmatch(fn("POLICY_SAME"))[1]
	want, _ := policyOf(t, fn, "scaler_policy")
	var reshaped map[string]any
	_ = json.Unmarshal([]byte(want), &reshaped)
	st := reshaped["Statement"].([]any)
	slices.Reverse(st)
	for _, x := range st {
		m := x.(map[string]any)
		m["Sid"] = "s"
		if a, ok := m["Action"].(string); ok {
			m["Action"] = []any{a}
		}
		m["Resource"] = []any{m["Resource"]}
	}
	shaped, _ := json.MarshalIndent(reshaped, "", "  ")
	cases := []struct {
		name, have string
		same       bool
	}{
		{"as sent", want, true},
		{"as IAM may hand it back", string(shaped), true},
		{"a widened action", strings.Replace(want, `"dynamodb:GetItem"`, `"dynamodb:*"`, 1), false},
		{"a statement more", strings.Replace(want, `]}`, `,{"Effect":"Allow","Action":"iam:PassRole","Resource":"*"}]}`, 1), false},
		{"the records' condition dropped", strings.Replace(want, `,"Condition":{"ForAllValues:StringEquals":{"dynamodb:LeadingKeys":["BROWSERTASK"]}}`, "", 1), false},
		{"a wildcard resource", strings.Replace(want, `task/planque-browser/*`, `task/*`, 1), false},
		{"another account", strings.ReplaceAll(want, "111122223333", "999988887777"), false},
		{"empty", "", false},
		{"none", "None", false},
	}
	for _, c := range cases {
		if c.have == want && c.name != "as sent" {
			t.Fatalf("%s: the case didn't change the policy", c.name)
		}
		cmd := exec.Command("python3", "-c", same, want)
		cmd.Stdin = strings.NewReader(c.have)
		err := cmd.Run()
		if _, exit := err.(*exec.ExitError); err != nil && !exit {
			t.Fatalf("python3: %v", err)
		}
		if (err == nil) != c.same {
			t.Errorf("%s: same=%v, want %v", c.name, err == nil, c.same)
		}
	}
}

// fakeScalerAWS keeps each inline policy written and hands it back, widened
// for the role named in WIDEN; answers that the setter, its role and URL
// exist (the URL's auth type is URL_AUTH, AWS_IAM by default); that the
// worker's task has the role TASK_ROLE (none by default) and its execution
// role a policy naming an ECS action when ECS_IN_EXEC is set; and that the
// rule has a stray target besides the setter.
const fakeScalerAWS = `#!/usr/bin/env bash
echo "$*" >> "$AWS_LOG"
args=("$@")
val() { local i; for ((i=0;i<${#args[@]};i++)); do if [[ "${args[i]}" == "$1" ]]; then echo "${args[i+1]}"; return; fi; done; }
case "$*" in
  *"iam put-role-policy"*) printf '%s' "$(val --policy-document)" > "$AWS_DIR/policy-$(val --role-name)-$(val --policy-name)" ;;
  *"iam get-role-policy"*)
    f="$AWS_DIR/policy-$(val --role-name)-$(val --policy-name)"
    if [[ "$(val --role-name)" == planque-browser-exec ]]; then
      if [[ -n "${ECS_IN_EXEC:-}" ]]; then echo '{"Statement":[{"Effect":"Allow","Action":"ecs:UpdateService","Resource":"*"}]}'; else echo '{"Statement":[{"Effect":"Allow","Action":"secretsmanager:GetSecretValue","Resource":"x"}]}'; fi
    elif [[ "$(val --role-name)" == "${WIDEN:-}" ]]; then sed 's/"dynamodb:GetItem"/"dynamodb:*"/; s/"lambda:InvokeFunctionUrl"/"lambda:*"/' "$f"
    elif [[ -f "$f" ]]; then cat "$f"
    else exit 254; fi ;;
  *"iam get-role "*) echo "arn:aws:iam::111122223333:role/$(val --role-name)" ;;
  *"iam list-role-policies"*) echo "agent-keys" ;;
  *"iam list-attached-role-policies"*) echo "arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy" ;;
  *"describe-task-definition"*) echo "${TASK_ROLE:-None}" ;;
  *"lambda get-function "*) echo "arn:aws:lambda:eu-west-1:111122223333:function:planque-browser-scaler" ;;
  *"get-function-url-config"*AuthType*) echo "${URL_AUTH:-AWS_IAM}" ;;
  *"get-function-url-config"*) echo "https://abc.lambda-url.eu-west-1.on.aws/" ;;
  *"events put-rule"*) echo "arn:aws:events:eu-west-1:111122223333:rule/planque-browser-tasks" ;;
  *"list-targets-by-rule"*) printf 'setter\told\n' ;;
  *"add-permission"*) echo "An error occurred (ResourceConflictException): exists" >&2; exit 254 ;;
esac
`

// runScaler runs the deploy's scaler function, as written, against
// fakeScalerAWS with env set, and answers whether it finished and its log.
func runScaler(t *testing.T, env ...string) (bool, string) {
	t.Helper()
	fn := workerScript(t)
	dir := t.TempDir()
	for name, body := range map[string]string{
		"aws": fakeScalerAWS,
		// The build and the zip aren't what's under test.
		"go":  "#!/usr/bin/env bash\nwhile [[ $# -gt 0 ]]; do [[ $1 == -o ]] && touch \"$2\"; shift; done\n",
		"zip": "#!/usr/bin/env bash\ntouch \"$2\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(dir, "log")
	script := strings.Join([]string{
		"set -euo pipefail",
		scalerVars + ` ROOT=. MODE=up SCALER_ON=on LOW=1 HIGH=3`,
		`aws() ( command aws --region "$REGION" --output text "$@" )`,
		`say() { :; }; have() { :; }; step() { return 0; }`,
		fn("scaler_policy"), fn("invoke_policy"), fn("alarm_pattern"), fn("POLICY_SAME"),
		fn("put_policy"), fn("no_ecs_for_worker"), fn("scaler"),
		"scaler",
	}, "\n")
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "AWS_LOG="+log, "AWS_DIR="+dir), env...)
	err := cmd.Run()
	b, _ := os.ReadFile(log)
	return err == nil, string(b)
}

// The setter's deploy: its role's policy and planque's grant are each read
// back, its URL is AWS_IAM, it runs one at a time, its settings are the
// minimum, the maximum and planque's role, and the rule's one target is
// the setter with the alarm's fixed event, on a permission naming that
// rule alone. Any read-back that differs, a URL that isn't AWS_IAM, or a
// worker that could call ECS stops the run before the next step.
func TestTheSettersDeployStopsOnAnyWiderGrant(t *testing.T) {
	ok, log := runScaler(t)
	if !ok {
		t.Fatalf("the setter's deploy failed:\n%s", log)
	}
	for _, want := range []string{
		"iam put-role-policy --role-name planque-browser-scaler --policy-name planque-browser-scaler",
		"iam put-role-policy --role-name planque-lambda --policy-name browser-scaler",
		"BROWSER_CLUSTER=planque-browser,BROWSER_SERVICE=worker,BROWSER_MIN_TASKS=1,BROWSER_MAX_TASKS=3,PLANQUE_TABLE=planque,PLANQUE_ROLE=planque-lambda",
		"put-function-concurrency --function-name planque-browser-scaler --reserved-concurrent-executions 1",
		`"clusterArn":["arn:aws:ecs:eu-west-1:111122223333:cluster/planque-browser"],"lastStatus":["RUNNING"]`,
		`\"rawPath\": \"/v1/count\"`, `\"domainName\": \"schedule.internal\"`,
		"remove-targets --rule planque-browser-tasks --ids old",
		"add-permission --function-name planque-browser-scaler --statement-id tasks-rule --principal events.amazonaws.com --action lambda:InvokeFunction --source-arn arn:aws:events:eu-west-1:111122223333:rule/planque-browser-tasks",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the deploy didn't %s", want)
		}
	}
	if strings.Contains(log, "remove-targets --rule planque-browser-tasks --ids setter") {
		t.Error("the deploy removed the setter's own target")
	}
	for _, c := range []struct {
		env, never string
	}{
		{"WIDEN=planque-browser-scaler", "update-function-code"},
		{"WIDEN=planque-lambda", "events put-rule"},
		{"URL_AUTH=NONE", "--policy-name browser-scaler"},
		{"ECS_IN_EXEC=1", "update-function-code"},
		{"TASK_ROLE=arn:aws:iam::111122223333:role/task", "update-function-code"},
	} {
		ok, log := runScaler(t, c.env)
		if ok || strings.Contains(log, c.never) {
			t.Errorf("%s: finished=%v, and went on to %q:\n%s", c.env, ok, c.never, log)
		}
	}
}

// The worker's task has no role to call AWS with, so nothing but the setter
// can change the count or a task's protection.
func TestTheWorkersTaskHasNoRole(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)td=\$\(python3 -c '(import json,sys\n.*?)' \\`).FindSubmatch(raw)
	if m == nil || strings.Contains(string(m[1]), "taskRoleArn") {
		t.Fatal("the worker's task definition names a task role, or is missing")
	}
}
