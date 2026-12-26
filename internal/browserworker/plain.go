package browserworker

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/html"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/egress"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/webbotauth"
)

// A plain session (browser.Start.Plain) runs no browser. Its Open reads one
// product page by plain GET and answers the page's URL and its product's
// structured data (readProductHTML), nothing else: no text, field, link or
// title. It's the hosted browser's own read, minus the browser, and held to
// the same bounds:
//
//   - only the session's sites, on 443, by name: each address a name
//     resolves to is checked public when its connection is dialled, in the
//     dialer's Control, so a name that answers a public address and then a
//     private one is refused at the second dial (no connection is reused:
//     each request dials, resolves and checks afresh); no proxy is used,
//     since one would put the proxy's address in Control's place;
//   - robots.txt, and one spacing per host shared with every session of the
//     worker (robotsAllow, Local.pace), for the page and each redirect hop;
//     robots.txt itself is read through the same guarded client;
//   - the agent's signature (Web Bot Auth) and its own User-Agent, the
//     product token and its directory: a plain GET says it's the agent, not
//     a browser; no cookie, no credential and no state, from the session or
//     anywhere;
//   - at most browser.MaxPlainRedirects redirects, each to an https page on
//     the sites, and robots.txt's, checked like the first; a page of at most
//     browser.MaxPlainPage bytes counted after decoding; header bytes capped;
//     the whole read bounded by the call.
//
// It takes only the sites and the pace: never page hosts, submits, holds or
// GPC, and no state. A plain session's refusal is a browser.PlainReadError.
type plainSession struct {
	id    string
	owner *Local
	sites []string
	// shim is a session of no browser, for robotsAllow: the worker's pace and
	// robots.txt, read through the plain client.
	shim   *session
	client *http.Client
	// catalog: Open reads the product from the shop's public catalog
	// (catalog.go), not from the page's structured data.
	catalog bool
	ua      string
	// dial reaches an address the dialer checked; tests reach their own
	// servers with it. Nil, the network.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// plainWait bounds a plain read when its call sets no deadline.
const plainWait = 30 * time.Second

// startPlain is Start for browser.Start.Plain: it launches nothing. The
// worker reads a page by plain GET only as its agent, so a worker with no
// agent starts none.
func (l *Local) startPlain(start browser.Start) (browser.Session, error) {
	if l.Agent == nil || l.Agent.Signer == nil {
		return nil, errors.New("a plain read is signed as the agent, and this worker has none")
	}
	// Only the sites and the pace: a plain read carries nobody's state and
	// reaches no page host.
	if len(start.State) > 0 || len(start.PageHosts) > 0 || len(start.Submits) > 0 || start.HoldSends || start.GPC || start.Downloads {
		return nil, errors.New("a plain read takes only its sites and its pace")
	}
	// Only the sites it names: planque never starts one with none (a grant
	// with no sites is refused first), and the worker holds that itself.
	if len(start.Sites) == 0 {
		return nil, errors.New("a plain read reaches only the sites it names, and names none")
	}
	p := &plainSession{id: "p_" + rand.Text(), owner: l, sites: start.Sites, catalog: start.Catalog}
	p.ua = l.Agent.Token + " (+" + l.Agent.Signer.Agent + ")"
	p.client = p.newClient()
	p.shim = &session{owner: l, agent: l.Agent, ua: p.ua, logger: l.Logger, robotsHTTP: p.client}
	return p, nil
}

func (p *plainSession) log() *slog.Logger {
	if p.owner != nil && p.owner.Logger != nil {
		return p.owner.Logger
	}
	return slog.Default()
}

// newClient is the plain read's own client: no proxy, no cookie jar, no
// kept connection, the address checked at each dial, the header capped. It
// follows robots.txt's redirects (up to five, RFC 9309), each checked as a
// page's; a page's are followed by Open itself, hop by hop.
func (p *plainSession) newClient() *http.Client {
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            p.dialChecked,
		DisableKeepAlives:      true,
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  15 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
	if p.owner != nil && p.owner.AllowLocal {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // tests' TLS servers only
	}
	return &http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= browser.MaxPlainRedirects {
			return errors.New("robots.txt redirected too often")
		}
		if why := p.urlRefusal(r.URL); why != "" {
			return errors.New("robots.txt redirected to a page the read can't open: " + why)
		}
		// A signature is for its own authority: a redirect to another host
		// is signed anew for that host, never handed the first one's.
		for k, v := range p.owner.Agent.Signer.Request(webbotauth.Authority(r.URL.Scheme, r.URL.Host)) {
			r.Header.Set(k, v)
		}
		return nil
	}}
}

// dialChecked dials host:port as the plain read may: a name of the
// session's sites, on 443, every address it resolves to public, and the
// address dialled checked again in the dialer's Control. A test's mapped
// host (Options.Map, with AllowLocal) dials its server on loopback.
func (p *plainSession) dialChecked(ctx context.Context, network, hostport string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return nil, err
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if why := p.hostRefusal(host, port); why != "" {
		return nil, &browser.PlainReadError{Code: why}
	}
	l := p.owner
	if to, ok := l.Map[net.JoinHostPort(host, port)]; ok && l.AllowLocal {
		return p.dialAddr(ctx, network, to)
	}
	ips, err := p.lookup(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("%s couldn't be resolved", host)
	}
	// Every address must be public: a name that answers one private address
	// among public ones is refused whole, not retried on another.
	for _, ip := range ips {
		if !p.addrAllowed(ip) {
			return nil, &browser.PlainReadError{Code: browser.CodeAddressPrivate}
		}
	}
	return p.dialAddr(ctx, network, net.JoinHostPort(ips[0].Unmap().String(), port))
}

// dialAddr dials addr with Control checking the address the socket is
// connected to: public, or loopback in a test.
func (p *plainSession) dialAddr(ctx context.Context, network, addr string) (net.Conn, error) {
	if p.dial != nil {
		ap, err := netip.ParseAddrPort(addr)
		if err != nil || !p.addrAllowed(ap.Addr()) {
			return nil, &browser.PlainReadError{Code: browser.CodeAddressPrivate}
		}
		return p.dial(ctx, network, addr)
	}
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !p.addrAllowed(ap.Addr()) {
			return &browser.PlainReadError{Code: browser.CodeAddressPrivate}
		}
		return nil
	}}
	return d.DialContext(ctx, network, addr)
}

func (p *plainSession) addrAllowed(ip netip.Addr) bool {
	if p.owner != nil && p.owner.AllowLocal && ip.Unmap().IsLoopback() {
		return true
	}
	return egress.Public(ip)
}

func (p *plainSession) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if p.owner != nil && p.owner.Resolve != nil {
		return p.owner.Resolve(ctx, host)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// hostRefusal is why the read may not reach host on port, as a code, or "":
// a name, never an address, of the session's sites, on 443 (a test's
// mapped host aside).
func (p *plainSession) hostRefusal(host, port string) string {
	if _, err := netip.ParseAddr(host); err == nil {
		return browser.CodeAddressPrivate
	}
	if len(p.sites) > 0 && !listed(host, p.sites) {
		return browser.CodeSiteNotListed
	}
	if port != "443" {
		if _, mapped := p.owner.Map[net.JoinHostPort(host, port)]; !(mapped && p.owner.AllowLocal) {
			return browser.CodeBadURL
		}
	}
	return ""
}

// urlRefusal is why a page's or a redirect's URL can't be read, as a code,
// or "": https, no credentials in it, a host the read may reach.
func (p *plainSession) urlRefusal(u *url.URL) string {
	if u == nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return browser.CodeBadURL
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return p.hostRefusal(strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")), port)
}

// resolveRefusal is why u's host can't be reached, as a code, or "": every
// address it resolves to now must be public. A test's mapped host isn't
// resolved.
func (p *plainSession) resolveRefusal(ctx context.Context, u *url.URL) string {
	host, port := strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")), u.Port()
	if port == "" {
		port = "443"
	}
	if _, ok := p.owner.Map[net.JoinHostPort(host, port)]; ok && p.owner.AllowLocal {
		return ""
	}
	ips, err := p.lookup(ctx, host)
	if err != nil || len(ips) == 0 {
		return browser.CodePlainUnreachable
	}
	for _, ip := range ips {
		if !p.addrAllowed(ip) {
			return browser.CodeAddressPrivate
		}
	}
	return ""
}

func (p *plainSession) ID() string { return p.id }

// Open reads raw's page by plain GET, following its redirects hop by hop,
// each held to the same checks and robots.txt, and answers the page it
// reached with its product's structured data (nil when it states none).
func (p *plainSession) Open(ctx context.Context, raw string) (browser.Page, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, plainWait)
		defer cancel()
	}
	u, err := url.Parse(raw)
	if err != nil {
		return browser.Page{}, &browser.PlainReadError{Code: browser.CodeBadURL}
	}
	for hop := 0; ; hop++ {
		if why := p.urlRefusal(u); why != "" {
			return browser.Page{}, &browser.PlainReadError{Code: why}
		}
		u.Fragment, u.RawFragment = "", ""
		// The host's addresses before robots.txt is asked for, so a private one
		// is answered as what it is; each dial checks them again.
		if why := p.resolveRefusal(ctx, u); why != "" {
			return browser.Page{}, &browser.PlainReadError{Code: why}
		}
		switch p.shim.robotsAllow(ctx, u, p.shim.rest.now()) {
		case robotsRefuse:
			p.log().Info("robots.txt refused a plain read", slog.String("host", u.Hostname()))
			return browser.Page{}, &browser.PlainReadError{Code: browser.CodePlainRobots}
		case robotsClosed:
			return browser.Page{}, &browser.PlainReadError{Code: browser.CodePlainPacedClosed}
		case robotsBusy:
			return browser.Page{}, &browser.PacedError{RetryAfter: int(max(p.shim.paceWait.Swap(0), 1))}
		}
		res, err := p.get(ctx, u)
		if err != nil {
			if pe := (*browser.PlainReadError)(nil); errors.As(err, &pe) {
				return browser.Page{}, pe
			}
			p.log().Info("a plain read's page wasn't reached", slog.String("host", u.Hostname()), logerr.Err(err))
			return browser.Page{}, &browser.PlainReadError{Code: browser.CodePlainUnreachable}
		}
		if res.StatusCode >= 300 && res.StatusCode < 400 && res.Header.Get("Location") != "" {
			loc := res.Header.Get("Location")
			res.Body.Close()
			if hop+1 > browser.MaxPlainRedirects {
				return browser.Page{}, &browser.PlainReadError{Code: browser.CodePlainRedirects}
			}
			next, err := u.Parse(loc)
			if err != nil {
				return browser.Page{}, &browser.PlainReadError{Code: browser.CodeBadURL}
			}
			u = next
			continue
		}
		defer res.Body.Close()
		page, doc, err := p.page(u, res)
		if err != nil || !p.catalog {
			return page, err
		}
		page.Product, err = p.catalogProduct(ctx, u, res.Header, doc)
		if err != nil {
			return browser.Page{}, err
		}
		return page, nil
	}
}

// get sends one GET of u: signed for u's authority, the agent's
// User-Agent, and nothing else of anyone's.
func (p *plainSession) get(ctx context.Context, u *url.URL) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, &browser.PlainReadError{Code: browser.CodeBadURL}
	}
	for k, v := range p.owner.Agent.Signer.Request(webbotauth.Authority(u.Scheme, u.Host)) {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", p.ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	tr := p.client.Transport
	// The page's own redirects are Open's to follow, hop by hop.
	return (&http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
}

// page is the answer for a page that wasn't a redirect: its product, read
// from at most browser.MaxPlainPage decoded bytes of HTML.
func (p *plainSession) page(u *url.URL, res *http.Response) (browser.Page, *html.Node, error) {
	if res.StatusCode != http.StatusOK {
		return browser.Page{}, nil, &browser.PlainReadError{Code: browser.CodePlainStatus, Status: res.StatusCode}
	}
	mt, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if mt != "text/html" && mt != "application/xhtml+xml" {
		return browser.Page{}, nil, &browser.PlainReadError{Code: browser.CodePlainNotHTML}
	}
	// The body as decoded (the transport undoes gzip): one byte past the cap
	// read is a page too big, never a page cut short.
	body, err := io.ReadAll(io.LimitReader(res.Body, browser.MaxPlainPage+1))
	if err != nil {
		return browser.Page{}, nil, &browser.PlainReadError{Code: browser.CodePlainUnreachable}
	}
	if len(body) > browser.MaxPlainPage {
		return browser.Page{}, nil, &browser.PlainReadError{Code: browser.CodePlainTooBig}
	}
	doc, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return browser.Page{}, nil, &browser.PlainReadError{Code: browser.CodePlainNotHTML}
	}
	return browser.Page{URL: u.String(), Product: readProductHTML(doc, u)}, doc, nil
}

// A plain session runs no browser: it opens pages, and does nothing else.
var errPlainOnly = errors.New("a plain read only opens a page")

func (p *plainSession) Do(context.Context, browser.Step) (browser.Page, error) {
	return browser.Page{}, errPlainOnly
}
func (p *plainSession) Screenshot(context.Context) ([]byte, error) { return nil, errPlainOnly }
func (p *plainSession) Input(context.Context, browser.Input) error { return errPlainOnly }
func (p *plainSession) Frame(context.Context) ([]byte, error)      { return nil, errPlainOnly }

// Close ends it: there's no browser, and no state to give back.
func (p *plainSession) Close(context.Context) ([]byte, error) { return nil, nil }
