// Command browsersetter is the hosted browser's pool setter, run as its own
// Lambda function that only planque may invoke (internal/browsersetter):
// it sets the worker service's desired count, clamped to its own minimum and
// maximum, and protects a task holding a live session from scale-in.
//
// Its settings, set by the deploy and never by planque:
//
//	BROWSER_CLUSTER, BROWSER_SERVICE    the worker's cluster and service
//	BROWSER_MIN_TASKS, BROWSER_MAX_TASKS the bounds every count is clamped to
//	PLANQUE_TABLE                       the table holding the pool's records
//	AWS_REGION                          set by Lambda
package main

import (
	"fmt"
	"os"
	"strconv"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/browsersetter"
	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/store"
)

func main() {
	s, err := fromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "browsersetter:", err)
		os.Exit(1)
	}
	if !lambda.Running() {
		fmt.Fprintln(os.Stderr, "browsersetter: runs only as a Lambda function, invoked directly")
		os.Exit(1)
	}
	if err := lambda.StartRaw(s.Handle); err != nil {
		fmt.Fprintln(os.Stderr, "browsersetter:", err)
		os.Exit(1)
	}
}

// fromEnv builds the setter from its settings, refusing any that's missing
// or out of bounds.
func fromEnv(get func(string) string) (*browsersetter.Setter, error) {
	cluster, service, table, region := get("BROWSER_CLUSTER"), get("BROWSER_SERVICE"), get("PLANQUE_TABLE"), get("AWS_REGION")
	if cluster == "" || service == "" || table == "" || region == "" {
		return nil, fmt.Errorf("BROWSER_CLUSTER, BROWSER_SERVICE, PLANQUE_TABLE and AWS_REGION must all be set")
	}
	lo, err1 := strconv.Atoi(get("BROWSER_MIN_TASKS"))
	hi, err2 := strconv.Atoi(get("BROWSER_MAX_TASKS"))
	if err1 != nil || err2 != nil || lo < 0 || hi < 1 || lo > hi {
		return nil, fmt.Errorf("BROWSER_MIN_TASKS and BROWSER_MAX_TASKS are %q and %q: whole numbers, 0 <= min <= max, max >= 1",
			get("BROWSER_MIN_TASKS"), get("BROWSER_MAX_TASKS"))
	}
	creds := awsapi.FromEnv
	return &browsersetter.Setter{
		ECS: &awsapi.Client{Service: "ecs", Region: region, Target: "AmazonEC2ContainerServiceV20141113",
			JSONType: "application/x-amz-json-1.1", Creds: creds},
		KV: &store.Dynamo{Table: table, API: &awsapi.Client{Service: "dynamodb", Region: region,
			Target: "DynamoDB_20120810", JSONType: "application/x-amz-json-1.0", Creds: creds}},
		Cluster: cluster, Service: service, Min: lo, Max: hi,
	}, nil
}
