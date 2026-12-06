// Command payproxy is the pay tasks' one way out (the threat model's T3):
// a CONNECT proxy in the pay VPC that tunnels a pay task to the sites that
// task may reach (internal/payproxy), by exact host, on 443, to public
// addresses it resolved itself, and only when the tunnel's TLS server name
// is the host it CONNECTed to. It logs a host and an outcome, nothing else.
//
//	PAYPROXY_LISTEN   where it listens (default :3128)
//	PAY_CLUSTER       the pay tasks' ECS cluster
//	PLANQUE_PAY_URL   planque's AWS_IAM function URL, which every pay task reaches
//	AWS_REGION        the region it signs for
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/browserworker"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/payproxy"
	"github.com/kiff/planque/internal/paytask"
)

// stripeAPI is the host every pay task reads its card from.
const stripeAPI = "api.stripe.com"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("payproxy ended", logerr.Err(err))
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cluster := strings.TrimSpace(os.Getenv("PAY_CLUSTER"))
	region := strings.TrimSpace(os.Getenv("AWS_REGION"))
	planqueHost, err := payHost(os.Getenv("PLANQUE_PAY_URL"))
	if err != nil || cluster == "" || region == "" {
		return errors.New("PAY_CLUSTER, PLANQUE_PAY_URL (https, a host only) and AWS_REGION are required")
	}
	listen := strings.TrimSpace(os.Getenv("PAYPROXY_LISTEN"))
	if listen == "" {
		listen = ":3128"
	}
	hc := &http.Client{Timeout: 10 * time.Second}
	creds := func(ctx context.Context) (awsapi.Credentials, error) { return paytask.TaskCredentials(ctx, hc) }
	ecs := &awsapi.Client{Service: "ecs", Region: region, Target: "AmazonEC2ContainerServiceV20141113", JSONType: "application/x-amz-json-1.1",
		Creds: func() (awsapi.Credentials, error) { return creds(context.Background()) }}
	sites := &payproxy.Sites{ECS: ecs, Cluster: cluster, Always: []string{planqueHost, stripeAPI},
		Planque: &paytask.Planque{URL: "https://" + planqueHost, Region: region, Creds: creds, HTTP: hc}}
	p := &browserworker.Proxy{Listen: listen, SitesFor: sites.For, Exact: true, CheckSNI: true, Logger: log}
	addr, err := p.Start()
	if err != nil {
		return err
	}
	log.Info("payproxy listening", slog.String("addr", addr))
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	<-stop
	return p.Close()
}

// payHost is planque's pay URL's host: https, no path, port or user.
func payHost(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Port() != "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		return "", errors.New("not an https host")
	}
	return strings.ToLower(u.Hostname()), nil
}
