// Command browserscaler is the hosted browser's task setter
// (docs/browser-scale-out.md §2): a Lambda behind an AWS_IAM function URL
// that sets the worker service's desired count between its own minimum and
// maximum, and protects a task from scale-in while planque's record says a
// session runs there. planque's role may only invoke it; it holds the only
// ECS actions on the worker's service.
//
//	BROWSER_CLUSTER     the worker's ECS cluster
//	BROWSER_SERVICE     the worker's ECS service
//	BROWSER_MIN_TASKS   the fewest tasks (set by the deploy)
//	BROWSER_MAX_TASKS   the most tasks (set by the deploy)
//	PLANQUE_TABLE       planque's DynamoDB table (its task records only)
//	PLANQUE_ROLE        planque's role name: the one caller it takes
//	AWS_REGION          the region it signs for
package main

import (
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/browserscale"
	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	s, role, err := setterFromEnv(os.Getenv, log)
	if err != nil {
		log.Error("browserscaler can't start", logerr.Err(err))
		os.Exit(1)
	}
	if !lambda.Running() {
		log.Error("browserscaler runs only as a Lambda")
		os.Exit(1)
	}
	h := s.Handler(
		func(r *http.Request) string { return lambda.IAMCaller(r.Context()) },
		func(arn string) bool { return browserscale.RoleOf(arn) == role },
		func(r *http.Request) bool { return lambda.Scheduled(r.Context()) })
	if err := lambda.Start(h, nil); err != nil {
		log.Error("browserscaler ended", logerr.Err(err))
		os.Exit(1)
	}
}

// setterFromEnv is the setter as its environment sets it, and the role
// name of the one caller it takes.
func setterFromEnv(env func(string) string, log *slog.Logger) (*browserscale.Setter, string, error) {
	lo, err1 := strconv.Atoi(strings.TrimSpace(env("BROWSER_MIN_TASKS")))
	hi, err2 := strconv.Atoi(strings.TrimSpace(env("BROWSER_MAX_TASKS")))
	region, table, role := strings.TrimSpace(env("AWS_REGION")), strings.TrimSpace(env("PLANQUE_TABLE")), strings.TrimSpace(env("PLANQUE_ROLE"))
	if err1 != nil || err2 != nil || region == "" || table == "" || role == "" || strings.ContainsAny(role, "/:") {
		return nil, "", errors.New("BROWSER_MIN_TASKS, BROWSER_MAX_TASKS, AWS_REGION, PLANQUE_TABLE and PLANQUE_ROLE (a role's name) are required")
	}
	creds := awsapi.FromEnv
	s := &browserscale.Setter{
		ECS: &awsapi.Client{Service: "ecs", Region: region, Target: "AmazonEC2ContainerServiceV20141113", JSONType: "application/x-amz-json-1.1", Creds: creds},
		Records: &store.Dynamo{Table: table, API: &awsapi.Client{Service: "dynamodb", Region: region,
			Target: "DynamoDB_20120810", JSONType: "application/x-amz-json-1.0", Creds: creds}},
		Cluster: strings.TrimSpace(env("BROWSER_CLUSTER")), Service: strings.TrimSpace(env("BROWSER_SERVICE")),
		Min: lo, Max: hi, Log: log,
	}
	if err := s.Check(); err != nil {
		return nil, "", err
	}
	// The deploy's own cap (deploy/browserworker/aws.sh TASKS_MOST): a maximum past it is a setting gone wrong.
	if hi > tasksMost {
		return nil, "", errors.New("BROWSER_MAX_TASKS is past the deploy's cap")
	}
	return s, role, nil
}

// tasksMost is the deploy's cap on the worker's tasks: raising it is a
// change of its own, with its monthly cost (§6).
const tasksMost = 10
