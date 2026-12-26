// Package browserworker is the browser worker (kiff/planque#86, step 2):
// a headless Chromium driven over its debugging pipe with nothing but the
// standard library, one isolated browser context per session, an egress
// proxy the browser goes out through, and the HTTP API planque's client
// calls. It reports facts about a page; planque decides.
package browserworker

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"github.com/kiff/planque/internal/browser"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kiff/planque/internal/egress"
)

// Proxy is the egress one session's browser goes out through: a CONNECT
// proxy on loopback that resolves each host itself, connects only to
// public addresses (egress.Public), and only to the session's sites when
// it has a list. https only: a plain request is refused. The browser
// connects to the address the proxy chose, by address, so a name rebound
// to a private address after resolution reaches nothing. One proxy per
// session, so a session's sites never apply to another's.
type Proxy struct {
	// Sites are the only hosts (and subdomains) reached; nil, any public site.
	Sites []string
	// hold: a view act runs on the session, and no new connection opens
	// (Hold). A WebSocket's handshake always takes a connection of its own,
	// so none reaches a site meanwhile, from the page or any worker.
	hold atomic.Bool
	// held counts the connections refused since the hold began.
	held atomic.Int32
	// own is the worker's own mark on a CONNECT (its robots.txt reads), which
	// the hold lets through: a random value per proxy, set at Start, that the
	// browser can't send (it writes no CONNECT headers of its own).
	own string
	// Resolve looks a host up; nil, the system resolver. Tests give one.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// AllowLocal lets tests reach a shop on loopback, over plain http too.
	AllowLocal bool
	// Map, tests only with AllowLocal, sends a host:port to a loopback
	// address instead: "shop.example:443" to the test shop's TLS server.
	Map    map[string]string
	Logger *slog.Logger

	// The pay proxy's settings (cmd/payproxy), all off for a session's or a
	// payment's own proxy:
	//
	// Listen is where it listens; empty, a loopback port.
	Listen string
	// SitesFor, when set, gives the sites for the connection's source
	// address (one pay task's ENI) instead of Sites: an error, or none,
	// refuses the connection.
	SitesFor func(ctx context.Context, from netip.Addr) ([]string, error)
	// Exact lists exact hosts only: no subdomain of a listed site.
	Exact bool
	// CheckSNI reads the tunnel's TLS ClientHello before any byte goes
	// out, and refuses a server name that isn't the CONNECT host, or no
	// TLS at all.
	CheckSNI bool
	// Upstream, when set, is the proxy every tunnel goes out through, by
	// CONNECT (a pay task's browser, through the pay proxy): this proxy
	// still refuses addresses and unlisted hosts, and the upstream
	// resolves.
	Upstream string

	mu sync.Mutex
	ln net.Listener
	// shut refuses every connection (Shut); open are the ones being served.
	shut bool
	open map[net.Conn]struct{}
	// refused counts what the proxy refused, for tests and the log: read
	// it with Refused, under the lock its writer holds.
	refused int
	// challenge is why the first host refused since ResetChallenge was a
	// captcha's or a bot check's (browser.ChallengeHost), "" when none was:
	// a page that loads one is being challenged, and the hosted browser stops.
	challenge atomic.Value
}

// Refused is how many connections the proxy refused so far.
func (p *Proxy) Refused() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refused
}

// Start listens on loopback and serves until Close.
func (p *Proxy) Start() (addr string, err error) {
	listen := p.Listen
	if listen == "" {
		listen = "127.0.0.1:0"
	}
	p.ln, err = net.Listen("tcp", listen)
	if err != nil {
		return "", err
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		p.ln.Close()
		return "", err
	}
	p.own = hex.EncodeToString(b[:])
	go func() {
		for {
			c, err := p.ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p.ln.Addr().String(), nil
}

// Close stops listening.
func (p *Proxy) Close() error {
	if p.ln == nil {
		return nil
	}
	return p.ln.Close()
}

func (p *Proxy) log() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return slog.Default()
}

func (p *Proxy) refuse(c net.Conn, status int, why string) {
	p.mu.Lock()
	p.refused++
	p.mu.Unlock()
	fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", status, http.StatusText(status), len(why), why)
	c.Close()
}

// serve handles one connection from the browser: a CONNECT to a site's
// 443, checked, then bytes both ways.
func (p *Proxy) serve(c net.Conn) {
	if !p.enter(c) {
		c.Close()
		return
	}
	defer p.leave(c)
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
	req, err := http.ReadRequest(bufio.NewReader(c))
	if err != nil {
		c.Close()
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	if p.hold.Load() && (p.own == "" || req.Header.Get(ownHeader) != p.own) {
		p.held.Add(1)
		p.log().Info("egress held", slog.String("host", req.Host), slog.String("why", "a view act runs"))
		p.refuse(c, http.StatusForbidden, "no new connection while a view act runs")
		return
	}
	sites := p.Sites
	if p.SitesFor != nil {
		from, err := netip.ParseAddrPort(c.RemoteAddr().String())
		if err == nil {
			sites, err = p.SitesFor(req.Context(), from.Addr().Unmap())
		}
		if err != nil || len(sites) == 0 {
			p.log().Info("egress refused", slog.String("why", "no payment for this source"))
			p.refuse(c, http.StatusForbidden, "no payment for this source")
			return
		}
	}
	if req.Method != http.MethodConnect {
		if p.AllowLocal && req.URL != nil && req.URL.Scheme == "http" && isLoopback(req.URL.Hostname()) {
			p.plainLocal(c, req)
			return
		}
		host := ""
		if req.URL != nil {
			host = req.URL.Hostname()
		}
		p.log().Info("egress refused", slog.String("host", host), slog.String("why", "the browser reaches sites over https only"))
		p.refuse(c, http.StatusForbidden, "the browser reaches sites over https only")
		return
	}
	host, port, err := net.SplitHostPort(req.Host)
	if err != nil {
		p.refuse(c, http.StatusBadRequest, "bad host")
		return
	}
	var addr, why string
	if p.Upstream != "" {
		why = p.check(host, port, sites)
	} else {
		addr, why = p.resolve(req.Context(), host, port, sites)
	}
	// Tests only: a mapped host goes to its loopback address instead, a
	// listed site still, and a value with no port is refused, not used.
	if to, ok := p.Map[req.Host]; ok && p.AllowLocal && (len(sites) == 0 || p.listed(strings.ToLower(host), sites)) {
		if toHost, _, err := net.SplitHostPort(to); err == nil && isLoopback(toHost) {
			addr, why = to, ""
		}
	}
	if why != "" {
		if kind := browser.ChallengeHost(host); kind != "" {
			// The first names it, as browser.RefusedOf reads a page's loads.
			if !p.challenge.CompareAndSwap(nil, kind) {
				p.challenge.CompareAndSwap("", kind)
			}
		}
		p.log().Info("egress refused", slog.String("host", host), slog.String("why", why))
		p.refuse(c, http.StatusForbidden, why)
		return
	}
	var hello []byte
	if p.CheckSNI {
		// The client's first bytes are read before anything is dialed: a
		// server name that isn't the CONNECT host reaches nothing.
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
		name, read, err := serverName(c)
		if err != nil || !strings.EqualFold(strings.TrimSuffix(name, "."), strings.TrimSuffix(host, ".")) {
			p.log().Info("egress refused", slog.String("host", host), slog.String("why", "the TLS server name isn't the CONNECT host"))
			p.mu.Lock()
			p.refused++
			p.mu.Unlock()
			c.Close()
			return
		}
		hello = read
	}
	var up net.Conn
	if p.Upstream != "" && addr == "" {
		up, err = connectVia(p.Upstream, net.JoinHostPort(strings.ToLower(host), port))
	} else {
		up, err = net.DialTimeout("tcp", addr, 10*time.Second)
	}
	if err != nil {
		if p.CheckSNI {
			c.Close()
			return
		}
		p.refuse(c, http.StatusBadGateway, "couldn't reach "+host)
		return
	}
	p.log().Info("egress", slog.String("host", host))
	if hello != nil {
		if _, err := up.Write(hello); err != nil {
			up.Close()
			c.Close()
			return
		}
	} else {
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
	}
	go func() {
		_, _ = io.Copy(up, c)
		up.Close()
	}()
	_, _ = io.Copy(c, up)
	c.Close()
}

// check says why host:port may not go through an upstream, or "": a name,
// never an address, listed, on 443.
func (p *Proxy) check(host, port string, sites []string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if _, err := netip.ParseAddr(host); err == nil {
		return "the browser opens sites by name, never an address"
	}
	if len(sites) > 0 && !p.listed(host, sites) {
		return host + " isn't one of the session's sites"
	}
	if port != "443" {
		return "the browser reaches sites on 443 only"
	}
	return ""
}

// connectVia opens a tunnel to target through the proxy at upstream.
func connectVia(upstream, target string) (net.Conn, error) {
	up, err := net.DialTimeout("tcp", upstream, 10*time.Second)
	if err != nil {
		return nil, err
	}
	_ = up.SetDeadline(time.Now().Add(15 * time.Second))
	fmt.Fprintf(up, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	br := bufio.NewReader(up)
	res, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || res.StatusCode != http.StatusOK || br.Buffered() > 0 {
		up.Close()
		return nil, fmt.Errorf("the upstream proxy refused %s", target)
	}
	_ = up.SetDeadline(time.Time{})
	return up, nil
}

// resolve says where host:port may be reached, as an address, or why not.
func (p *Proxy) resolve(ctx context.Context, host, port string, sites []string) (addr, why string) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if p.AllowLocal && isLoopback(host) {
		return net.JoinHostPort(host, port), ""
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", "the browser opens sites by name, never an address"
	}
	if len(sites) > 0 && !p.listed(host, sites) {
		return "", host + " isn't one of the session's sites"
	}
	ips, err := p.lookup(ctx, host)
	if err != nil || len(ips) == 0 {
		return "", host + " couldn't be resolved"
	}
	// Every address must be public: a name that answers with one private
	// address among public ones is refused whole, not retried on another.
	local := true
	for _, ip := range ips {
		if p.AllowLocal && ip.IsLoopback() {
			continue
		}
		local = false
		if !egress.Public(ip) {
			return "", host + " resolves to an address that isn't public"
		}
	}
	if port != "443" && !local {
		return "", "the browser reaches sites on 443 only"
	}
	return net.JoinHostPort(ips[0].Unmap().String(), port), ""
}

func (p *Proxy) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if p.Resolve != nil {
		return p.Resolve(ctx, host)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func (p *Proxy) listed(host string, sites []string) bool {
	if p.Exact {
		for _, s := range sites {
			if host == s {
				return true
			}
		}
		return false
	}
	return listed(host, sites)
}

func listed(host string, sites []string) bool {
	for _, s := range sites {
		if host == s || strings.HasSuffix(host, "."+s) {
			return true
		}
	}
	return false
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// plainLocal forwards a plain-http request to a loopback shop: tests only.
func (p *Proxy) plainLocal(c net.Conn, req *http.Request) {
	defer c.Close()
	req.RequestURI = ""
	res, err := (&http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		p.refuse(c, http.StatusBadGateway, err.Error())
		return
	}
	defer res.Body.Close()
	_ = res.Write(c)
}

// Hold stops (on) or lets again (off) new connections through the proxy,
// while a view act runs.
func (p *Proxy) Hold(on bool) {
	if on {
		p.held.Store(0)
	}
	p.hold.Store(on)
}

// Shut ends every connection through the proxy and refuses each new one, the
// worker's own included, until it's opened again (on false): a resting
// session's page reaches nothing (rest.go). Ending the browser's side ends
// the site's with it.
func (p *Proxy) Shut(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.shut = on
	if on {
		for c := range p.open {
			c.Close()
		}
	}
}

// enter notes a connection as served, or answers false while the proxy is
// shut; leave forgets it.
func (p *Proxy) enter(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shut {
		return false
	}
	if p.open == nil {
		p.open = map[net.Conn]struct{}{}
	}
	p.open[c] = struct{}{}
	return true
}

func (p *Proxy) leave(c net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.open, c)
}

// Held is how many new connections were refused since the hold began.
func (p *Proxy) Held() int32 { return p.held.Load() }

// ownHeader carries the worker's own mark on a CONNECT (Own).
const ownHeader = "X-Worker-Own"

// Own is the header the worker's own requests through this proxy carry on
// their CONNECT, so a view act's hold doesn't refuse them.
func (p *Proxy) Own() http.Header { return http.Header{ownHeader: {p.own}} }

// Challenge is why a host the proxy refused since ResetChallenge was a
// captcha's or a bot check's, or "".
func (p *Proxy) Challenge() string {
	v, _ := p.challenge.Load().(string)
	return v
}

// ResetChallenge forgets the challenges seen: a new page starts clean.
func (p *Proxy) ResetChallenge() { p.challenge.Store("") }
