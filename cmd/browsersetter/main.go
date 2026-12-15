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
	"strings"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/browsersetter"
	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/store"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "check-roles" {
		// The deploy's read-back (deploy/browsersetter/aws.sh): exits 1, saying why, on any grant wider than the pool's.
		if err := checkRoles(os.Args[2:], os.ReadFile); err != nil {
			fmt.Fprintln(os.Stderr, "browsersetter check-roles:", err)
			os.Exit(1)
		}
		fmt.Println("the setter's, planque's and the worker's roles hold no other ECS action")
		return
	}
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
	if err1 != nil || err2 != nil || lo < 0 || hi < 1 || lo > hi || hi > browsersetter.MaxMost {
		return nil, fmt.Errorf("BROWSER_MIN_TASKS and BROWSER_MAX_TASKS are %q and %q: whole numbers, 0 <= min <= max, 1 <= max <= 10",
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

// checkRoles reads "region account cluster service table function pay", then policy files, each tagged setter=, planque= or
// worker=, and checks each role's policies (internal/browsersetter's CheckSetterRole and the rest). The setter's role
// must have at least one policy: a setter with none read back is refused, never passed.
func checkRoles(args []string, read func(string) ([]byte, error)) error {
	if len(args) < 7 {
		return fmt.Errorf("usage: check-roles <region> <account> <cluster> <service> <table> <setter function> <pay task> setter=<file>… [planque=<file>…] [worker=<file>…]")
	}
	pool := browsersetter.Pool{Region: args[0], Account: args[1], Cluster: args[2], Service: args[3], Table: args[4], Function: args[5], Pay: args[6]}
	docs := map[string][][]byte{}
	for _, a := range args[7:] {
		role, file, ok := strings.Cut(a, "=")
		if !ok || (role != "setter" && role != "planque" && role != "worker") {
			return fmt.Errorf("%q isn't setter=, planque= or worker= a file", a)
		}
		b, err := read(file)
		if err != nil {
			return err
		}
		docs[role] = append(docs[role], b)
	}
	if len(docs["setter"]) == 0 {
		return fmt.Errorf("no policy of the setter's role was read back")
	}
	if err := browsersetter.CheckSetterRole(pool, docs["setter"]...); err != nil {
		return err
	}
	if err := browsersetter.CheckPlanqueRole(pool, docs["planque"]...); err != nil {
		return err
	}
	return browsersetter.CheckWorkerRole(docs["worker"]...)
}
