// Command paytask is planque-pay's one task (internal/paytask): started by
// planque in ECS for one payment, it claims its assignment, reads the case's
// issued card from Stripe, pays the checkout once, reports, and exits. A
// task that runs past its deadline is stopped by ECS, and the case goes to
// KIFF's pull as unknown.
//
//	PAY_ASSIGNMENT        the assignment's id, the one value RunTask passes
//	PLANQUE_PAY_URL       planque's AWS_IAM function URL
//	AWS_REGION            the region it signs for
//	PLANQUE_BROWSER_PAY_SITES  the test shops it fills at, exact hosts only
//	PAY_STRIPE_SECRET     the secret holding its own Stripe test key ("key")
//	PAY_DEADLINE          how long the payment may run (default 4m)
//	PAY_CHECK             "network": check the pay network instead of paying
//	                      (deploy/pay/aws.sh check); no assignment needed
//	PAY_PROXY             the pay proxy, host:port: the browser's way out (its
//	                      Go calls take HTTPS_PROXY, set to the same proxy)
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/browserworker"
	"github.com/kiff/planque/internal/cardfill"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/payjob"
	"github.com/kiff/planque/internal/paytask"
	"github.com/kiff/planque/internal/secretstore"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		// The error never carries a number: every step's errors are written
		// that way.
		log.Error("paytask ended", logerr.Err(err))
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	assignment := strings.TrimSpace(os.Getenv("PAY_ASSIGNMENT"))
	payURL := strings.TrimSpace(os.Getenv("PLANQUE_PAY_URL"))
	region := strings.TrimSpace(os.Getenv("AWS_REGION"))
	if os.Getenv("PAY_CHECK") == "network" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := runCheck(ctx, exactHosts(os.Getenv("PLANQUE_BROWSER_PAY_SITES")), payURL, strings.TrimSpace(os.Getenv("PAY_PROXY"))); err != nil {
			return err
		}
		log.Info("pay network holds")
		return nil
	}
	if assignment == "" || !strings.HasPrefix(payURL, "https://") || region == "" {
		return errors.New("PAY_ASSIGNMENT, PLANQUE_PAY_URL (https) and AWS_REGION are required")
	}
	sites := exactHosts(os.Getenv("PLANQUE_BROWSER_PAY_SITES"))
	if len(sites) == 0 {
		return errors.New("no test shop listed: planque-pay fills nowhere")
	}
	upstream := strings.TrimSpace(os.Getenv("PAY_PROXY"))
	if upstream == "" {
		return errors.New("PAY_PROXY is required: the browser goes out through the pay proxy only")
	}
	deadline := 4 * time.Minute
	if d, err := time.ParseDuration(os.Getenv("PAY_DEADLINE")); err == nil && d > 0 && d <= 10*time.Minute {
		deadline = d
	}
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()

	hc := &http.Client{Timeout: 20 * time.Second}
	creds := func(ctx context.Context) (awsapi.Credentials, error) { return paytask.TaskCredentials(ctx, hc) }
	c, err := creds(ctx)
	if err != nil {
		return err
	}
	secrets := &awsapi.Client{Service: "secretsmanager", Region: region, Target: "secretsmanager", JSONType: "application/x-amz-json-1.1",
		Creds: func() (awsapi.Credentials, error) { return c, nil }}
	key, err := secretstore.Reader(secrets, strings.TrimSpace(os.Getenv("PAY_STRIPE_SECRET")), "key")(ctx)
	if err != nil {
		return errors.New("planque-pay's Stripe key couldn't be read")
	}
	reveal, err := paytask.NewReveal(strings.TrimSpace(key))
	if err != nil {
		return err
	}
	planque := &paytask.Planque{URL: payURL, Region: region, Creds: creds, HTTP: hc}
	worker := &browserworker.PayWorker{Mode: cardfill.Test, Sites: func(h string) bool { return sites[h] }, Upstream: upstream, Logger: log}

	res, err := paytask.Run(ctx, paytask.Steps{
		Claim: func(ctx context.Context) (paytaskAssignment, string, error) { return planque.Claim(ctx, assignment) },
		Card:  reveal.Card,
		Pay:   worker.Pay,
		Report: func(ctx context.Context, token string, r payResult) error {
			return planque.Report(ctx, assignment, token, r)
		},
		// The assignment, claimed once by this task, and KIFF's lease are the
		// pay-once guards: nothing else may pay this case.
		Arm: func(context.Context) error { return nil },
		// Why it ended without an order: the step, and its words once the
		// card canary has read them.
		Log: func(outcome, class, reason string) {
			log.Warn("paytask: no order", slog.String("outcome", outcome), slog.String("step", class), slog.String("reason", reason))
		},
	})
	if err != nil {
		return err
	}
	log.Info("paytask done", slog.String("outcome", res.Outcome), slog.String("ended", res.Ended))
	return nil
}

// exactHosts is the shops list as exact host names: planque-pay fills only
// at one of them, never a subdomain.
func exactHosts(v string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(v, ",") {
		if h := strings.ToLower(strings.TrimSpace(part)); h != "" && strings.Contains(h, ".") && !strings.ContainsAny(h, "/:@ ") {
			out[h] = true
		}
	}
	return out
}

type (
	paytaskAssignment = payjob.Assignment
	payResult         = payjob.PayResult
)
