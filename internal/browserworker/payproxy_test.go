package browserworker

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// payProxy is the pay proxy as cmd/payproxy runs it, in front of a TLS shop
// on loopback answering for shop.example:443: the sites by source, exact
// hosts, the server name checked. reached counts the shop's connections.
func payProxy(t *testing.T, sitesFor func(context.Context, netip.Addr) ([]string, error)) (addr string, reached *atomic.Int32) {
	t.Helper()
	reached = &atomic.Int32{}
	shop := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "the shop")
	}))
	shop.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			reached.Add(1)
		}
	}
	shop.StartTLS()
	t.Cleanup(shop.Close)
	p := &Proxy{SitesFor: sitesFor, Exact: true, CheckSNI: true, AllowLocal: true,
		Map: map[string]string{"shop.example:443": shop.Listener.Addr().String(), "pay.shop.example:443": shop.Listener.Addr().String()},
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}}
	addr, err := p.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return addr, reached
}

// tunnel opens hostport through proxy, then TLS naming server, and fetches
// /; it returns the CONNECT status line and the body, or the error.
func tunnel(t *testing.T, proxy, hostport, server string) (string, string, error) {
	t.Helper()
	c, err := net.DialTimeout("tcp", proxy, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, "CONNECT "+hostport+" HTTP/1.1\r\nHost: "+hostport+"\r\n\r\n")
	br := bufio.NewReader(c)
	res, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return "", "", err
	}
	if res.StatusCode != http.StatusOK {
		return res.Status, "", nil
	}
	tc := tls.Client(c, &tls.Config{ServerName: server, InsecureSkipVerify: true})
	if err := tc.Handshake(); err != nil {
		return res.Status, "", err
	}
	req, _ := http.NewRequest(http.MethodGet, "https://"+server+"/", nil)
	_ = req.Write(tc)
	got, err := http.ReadResponse(bufio.NewReader(tc), req)
	if err != nil {
		return res.Status, "", err
	}
	body, _ := io.ReadAll(got.Body)
	return res.Status, string(body), nil
}

// The pay proxy tunnels a pay task to its own case's shop, by the name it
// CONNECTed to; a TLS server name that isn't that host reaches nothing.
func TestPayProxyChecksTheServerName(t *testing.T) {
	addr, reached := payProxy(t, func(context.Context, netip.Addr) ([]string, error) { return []string{"shop.example"}, nil })
	if status, body, err := tunnel(t, addr, "shop.example:443", "shop.example"); err != nil || body != "the shop" {
		t.Fatalf("the case's shop: %s %q %v", status, body, err)
	}
	before := reached.Load()
	if _, body, err := tunnel(t, addr, "shop.example:443", "elsewhere.example"); err == nil || body != "" {
		t.Errorf("another server name went through: %q", body)
	}
	// Not TLS at all: plain bytes in the tunnel.
	c, _ := net.Dial("tcp", addr)
	_, _ = io.WriteString(c, "CONNECT shop.example:443 HTTP/1.1\r\nHost: shop.example:443\r\n\r\nGET / HTTP/1.1\r\nHost: shop.example\r\n\r\n")
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	all, _ := io.ReadAll(c)
	c.Close()
	if strings.Contains(string(all), "the shop") {
		t.Error("plain http went through the tunnel")
	}
	if reached.Load() != before {
		t.Errorf("the shop was reached %d more times", reached.Load()-before)
	}
}

// Sites are the source's, exact: a subdomain of the case's shop, another
// host, or a source with no payment is refused before anything is dialed.
func TestPayProxySitesBySourceExactly(t *testing.T) {
	var asked []netip.Addr
	addr, reached := payProxy(t, func(_ context.Context, from netip.Addr) ([]string, error) {
		asked = append(asked, from)
		return []string{"shop.example"}, nil
	})
	if status, _, _ := tunnel(t, addr, "pay.shop.example:443", "pay.shop.example"); !strings.Contains(status, "403") {
		t.Errorf("a subdomain: %s", status)
	}
	if status, _, _ := tunnel(t, addr, "other.example:443", "other.example"); !strings.Contains(status, "403") {
		t.Errorf("another host: %s", status)
	}
	if len(asked) != 2 || asked[0] != netip.MustParseAddr("127.0.0.1") {
		t.Errorf("sources asked: %v", asked)
	}
	none, noneReached := payProxy(t, func(context.Context, netip.Addr) ([]string, error) { return nil, errors.New("no task") })
	if status, _, _ := tunnel(t, none, "shop.example:443", "shop.example"); !strings.Contains(status, "403") {
		t.Errorf("a source with no payment: %s", status)
	}
	if reached.Load() != 0 || noneReached.Load() != 0 {
		t.Errorf("reached %d, %d", reached.Load(), noneReached.Load())
	}
}

// A pay task's browser goes out through the pay proxy: its own proxy still
// refuses addresses, unlisted hosts and other ports, then CONNECTs
// upstream, where the server name is checked.
func TestProxyGoesOutThroughItsUpstream(t *testing.T) {
	outer, reached := payProxy(t, func(context.Context, netip.Addr) ([]string, error) { return []string{"shop.example"}, nil })
	resolved := false
	inner := &Proxy{Sites: []string{"shop.example"}, Exact: true, Upstream: outer,
		Resolve: func(context.Context, string) ([]netip.Addr, error) { resolved = true; return nil, errors.New("no") }}
	addr, err := inner.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	if status, body, err := tunnel(t, addr, "shop.example:443", "shop.example"); err != nil || body != "the shop" {
		t.Fatalf("through the upstream: %s %q %v", status, body, err)
	}
	for _, hp := range []string{"203.0.113.9:443", "other.example:443", "shop.example:8443"} {
		if status := connect(t, addr, hp); !strings.Contains(status, "403") {
			t.Errorf("%s: %s", hp, status)
		}
	}
	if _, body, _ := tunnel(t, addr, "shop.example:443", "elsewhere.example"); body != "" {
		t.Error("another server name went through both proxies")
	}
	if resolved || reached.Load() != 1 {
		t.Errorf("resolved here %v; shop reached %d", resolved, reached.Load())
	}
}
