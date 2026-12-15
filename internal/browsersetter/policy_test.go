package browsersetter

import (
	"strings"
	"testing"
)

var pool = Pool{Region: "eu-west-1", Account: "111122223333", Cluster: "planque-browser", Service: "worker", Table: "planque", Function: "planque-browser-setter", Pay: "planque-pay"}

// The setter's role exactly as deploy/browsersetter/aws.sh writes it.
const setterRole = `{"Version":"2012-10-17","Statement":[
 {"Effect":"Allow","Action":"ecs:UpdateService","Resource":"arn:aws:ecs:eu-west-1:111122223333:service/planque-browser/worker"},
 {"Effect":"Allow","Action":["ecs:UpdateTaskProtection","ecs:DescribeTasks"],"Resource":"arn:aws:ecs:eu-west-1:111122223333:task/planque-browser/*"},
 {"Effect":"Allow","Action":"ecs:ListTasks","Resource":"*","Condition":{"ArnEquals":{"ecs:cluster":"arn:aws:ecs:eu-west-1:111122223333:cluster/planque-browser"}}},
 {"Effect":"Allow","Action":"dynamodb:GetItem","Resource":"arn:aws:dynamodb:eu-west-1:111122223333:table/planque","Condition":{"ForAllValues:StringEquals":{"dynamodb:LeadingKeys":["BROWSERPOOL"]}}},
 {"Effect":"Allow","Action":["logs:CreateLogStream","logs:PutLogEvents"],"Resource":"arn:aws:logs:eu-west-1:111122223333:log-group:/aws/lambda/planque-browser-setter:*"}]}`

func TestTheSettersRoleAsDeployedPasses(t *testing.T) {
	if err := CheckSetterRole(pool, []byte(setterRole)); err != nil {
		t.Fatal(err)
	}
}

// Any grant wider than the setter's own is refused: another action, another service or cluster, a wildcard, the
// whole table, or a NotAction.
func TestTheSettersRoleRefusesAnyOtherGrant(t *testing.T) {
	for name, swap := range map[string][2]string{
		"another ECS action":      {`"ecs:UpdateService"`, `["ecs:UpdateService","ecs:RegisterTaskDefinition"]`},
		"every ECS action":        {`"ecs:UpdateService"`, `"ecs:*"`},
		"another service":         {`service/planque-browser/worker`, `service/planque-browser/*`},
		"another cluster's tasks": {`task/planque-browser/*"},`, `task/*"},`},
		"list in any cluster":     {`"ArnEquals":{"ecs:cluster":"arn:aws:ecs:eu-west-1:111122223333:cluster/planque-browser"}`, `"ArnLike":{"ecs:cluster":"*"}`},
		"the whole table":         {`"ForAllValues:StringEquals":{"dynamodb:LeadingKeys":["BROWSERPOOL"]}`, `"Null":{"x":"false"}`},
		"another key":             {`["BROWSERPOOL"]`, `["BROWSERPOOL","TENANT#t_a"]`},
		"a write to the table":    {`"dynamodb:GetItem"`, `["dynamodb:GetItem","dynamodb:PutItem"]`},
		"passing a role":          {`"ecs:UpdateService"`, `["ecs:UpdateService","iam:PassRole"]`},
		"a NotAction":             {`"Action":"ecs:UpdateService"`, `"NotAction":"iam:*"`},
		"every action":            {`"ecs:UpdateService"`, `"*"`},
		// The logs grants only on the setter's own log group: PutLogEvents on
		// any other writes into that function's logs.
		"logs on any resource":         {`"arn:aws:logs:eu-west-1:111122223333:log-group:/aws/lambda/planque-browser-setter:*"`, `"*"`},
		"logs on any log group":        {`log-group:/aws/lambda/planque-browser-setter:*"`, `log-group:*"`},
		"another function's log group": {`/aws/lambda/planque-browser-setter:*"`, `/aws/lambda/planque:*"`},
		"a log group's prefix":         {`/aws/lambda/planque-browser-setter:*"`, `/aws/lambda/planque-browser-setter*"`},
	} {
		doc := strings.Replace(setterRole, swap[0], swap[1], 1)
		if doc == setterRole {
			t.Fatalf("%s: the swap didn't apply", name)
		}
		if err := CheckSetterRole(pool, []byte(doc)); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
}

// planque's role may hold the pay task's RunTask and an invoke of the setter, and no other ECS action.
func TestPlanquesRoleHoldsNoECSActionOnTheWorker(t *testing.T) {
	ok := `{"Statement":[{"Effect":"Allow","Action":"ecs:RunTask","Resource":"arn:aws:ecs:eu-west-1:111122223333:task-definition/planque-pay:*","Condition":{"ArnEquals":{"ecs:cluster":"arn:aws:ecs:eu-west-1:111122223333:cluster/planque-pay"}}},
	 {"Effect":"Allow","Action":"lambda:InvokeFunction","Resource":"arn:aws:lambda:eu-west-1:111122223333:function:planque-browser-setter"},
	 {"Effect":"Allow","Action":["dynamodb:GetItem","dynamodb:PutItem"],"Resource":"arn:aws:dynamodb:eu-west-1:111122223333:table/planque"}]}`
	if err := CheckPlanqueRole(pool, []byte(ok)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"Statement":{"Effect":"Allow","Action":"ecs:UpdateService","Resource":"*"}}`,
		`{"Statement":[{"Effect":"Allow","Action":["ecs:RunTask","ecs:UpdateTaskProtection"],"Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"ecs:*","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"ec*","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","NotAction":"iam:*","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"?cs:UpdateTaskProtection","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"*s:UpdateService","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"*:UpdateService","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"ec?:*","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"EC?:RunTask","Resource":"*"}]}`,
		// RunTask beyond the pay task: any definition, the worker's, or with no cluster bound.
		`{"Statement":[{"Effect":"Allow","Action":"ecs:RunTask","Resource":"*","Condition":{"ArnEquals":{"ecs:cluster":"arn:aws:ecs:eu-west-1:111122223333:cluster/planque-pay"}}}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"ecs:RunTask","Resource":"arn:aws:ecs:eu-west-1:111122223333:task-definition/planque-browser:*","Condition":{"ArnEquals":{"ecs:cluster":"arn:aws:ecs:eu-west-1:111122223333:cluster/planque-pay"}}}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"ecs:RunTask","Resource":"arn:aws:ecs:eu-west-1:111122223333:task-definition/planque-pay:*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"ecs:RunTask","Resource":"arn:aws:ecs:eu-west-1:111122223333:task-definition/planque-pay:*","Condition":{"ArnEquals":{"ecs:cluster":"arn:aws:ecs:eu-west-1:111122223333:cluster/planque-browser"}}}]}`,
	} {
		if err := CheckPlanqueRole(pool, []byte(ok), []byte(bad)); err == nil {
			t.Errorf("passed: %s", bad)
		}
	}
}

// The worker's task role, if it has one, holds no ECS action at all.
func TestTheWorkersRoleHoldsNoECSAction(t *testing.T) {
	if err := CheckWorkerRole([]byte(`{"Statement":[{"Effect":"Allow","Action":"secretsmanager:GetSecretValue","Resource":"arn:x"}]}`)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"Statement":[{"Effect":"Allow","Action":"ecs:UpdateTaskProtection","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","NotAction":"s3:*","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"?cs:UpdateTaskProtection","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"*s:UpdateTaskProtection","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"*:UpdateTaskProtection","Resource":"*"}]}`,
		`{"Statement":[{"Effect":"Allow","Action":"ec?:*","Resource":"*"}]}`,
	} {
		if err := CheckWorkerRole([]byte(bad)); err == nil {
			t.Errorf("passed: %s", bad)
		}
	}
	// A Deny never counts as a grant.
	if err := CheckWorkerRole([]byte(`{"Statement":[{"Effect":"Deny","Action":"ecs:*","Resource":"*"}]}`)); err != nil {
		t.Fatal(err)
	}
}

// A policy that can't be read is refused, never passed.
func TestAPolicyThatIsntOneIsRefused(t *testing.T) {
	for _, bad := range []string{`not json`, `{"Statement":"x"}`} {
		if CheckSetterRole(pool, []byte(bad)) == nil || CheckPlanqueRole(pool, []byte(bad)) == nil || CheckWorkerRole([]byte(bad)) == nil {
			t.Errorf("passed: %s", bad)
		}
	}
}

// Each logs action, granted on its own beside the deployed role, only on the
// setter's own log group: on any resource or another function's log group,
// PutLogEvents (or creating a stream or group there) writes into logs that
// aren't the setter's.
func TestEachLogsActionOnlyOnTheSettersLogGroup(t *testing.T) {
	for _, action := range []string{"logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"} {
		for _, resource := range []string{
			"*",
			"arn:aws:logs:eu-west-1:111122223333:log-group:*",
			"arn:aws:logs:eu-west-1:111122223333:log-group:/aws/lambda/planque:*",
			"arn:aws:logs:eu-west-1:111122223333:log-group:/aws/lambda/planque-browser-setter*",
		} {
			extra := `,{"Effect":"Allow","Action":"` + action + `","Resource":"` + resource + `"}]}`
			doc := strings.TrimSuffix(setterRole, "]}") + extra
			if err := CheckSetterRole(pool, []byte(doc)); err == nil {
				t.Errorf("%s on %s: passed", action, resource)
			}
		}
		own := `,{"Effect":"Allow","Action":"` + action + `","Resource":"arn:aws:logs:eu-west-1:111122223333:log-group:/aws/lambda/planque-browser-setter:*"}]}`
		if err := CheckSetterRole(pool, []byte(strings.TrimSuffix(setterRole, "]}")+own)); err != nil {
			t.Errorf("%s on the setter's own log group: %v", action, err)
		}
	}
}
