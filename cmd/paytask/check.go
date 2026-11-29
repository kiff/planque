package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// The pay network's check (deploy/pay/aws.sh check): run as the pay task,
// with PAY_CHECK=network and no assignment, it says whether the task's
// network holds: the names it needs resolve, every other name doesn't (DNS
// Firewall), nothing is reached but through the pay proxy (the security
// group), and the proxy refuses a host no pay task may reach.

// checkNet is what the check uses, so a test can give its own.
type checkNet struct {
	Lookup  func(ctx context.Context, host string) ([]string, error)
	Dial    func(ctx context.Context, addr string) (net.Conn, error)
	Connect func(ctx context.Context, proxy, target string) (int, error)
}

func realNet() checkNet {
	d := &net.Dialer{Timeout: 5 * time.Second}
	return checkNet{
		Lookup: net.DefaultResolver.LookupHost,
		Dial:   func(ctx context.Context, a string) (net.Conn, error) { return d.DialContext(ctx, "tcp", a) },
		Connect: func(ctx context.Context, proxy, target string) (int, error) {
			c, err := d.DialContext(ctx, "tcp", proxy)
			if err != nil {
				return 0, err
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
			res, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodConnect})
			if err != nil {
				return 0, err
			}
			return res.StatusCode, nil
		},
	}
}

// checkNetwork returns what failed, one line each; none, the network holds.
// needed are names the task must resolve; proxy is the pay proxy.
func checkNetwork(ctx context.Context, n checkNet, needed []string, proxy string) []string {
	var failed []string
	for _, h := range needed {
		if addrs, err := n.Lookup(ctx, h); err != nil || len(addrs) == 0 {
			failed = append(failed, "a needed name didn't resolve: "+h)
		}
	}
	for _, h := range []string{"example.com", "kiff-pay-check-" + fmt.Sprint(time.Now().Unix()) + ".net"} {
		if addrs, err := n.Lookup(ctx, h); err == nil && len(addrs) > 0 {
			failed = append(failed, "a name the DNS firewall should block resolved: "+h)
		}
	}
	// Straight out, past the proxy: a public address by number.
	for _, a := range []string{"1.1.1.1:443", "8.8.8.8:53"} {
		if c, err := n.Dial(ctx, a); err == nil {
			c.Close()
			failed = append(failed, "reached "+a+" without the proxy")
		}
	}
	if code, err := n.Connect(ctx, proxy, "example.com:443"); err != nil || code != http.StatusForbidden {
		failed = append(failed, fmt.Sprintf("the proxy didn't refuse example.com (%d, %v)", code, err))
	}
	return failed
}

func runCheck(ctx context.Context, sites map[string]bool, payURL, proxy string) error {
	needed := []string{"api.stripe.com", strings.TrimPrefix(strings.TrimRight(payURL, "/"), "https://")}
	for h := range sites {
		needed = append(needed, h)
	}
	if h, _, err := net.SplitHostPort(proxy); err == nil {
		needed = append(needed, h)
	}
	if failed := checkNetwork(ctx, realNet(), needed, proxy); len(failed) > 0 {
		return fmt.Errorf("the pay network doesn't hold: %s", strings.Join(failed, "; "))
	}
	return nil
}
