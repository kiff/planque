package browserworker

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/webbotauth"
)

// A site's page hosts (browser.Start.PageHosts): the hosts its pages load
// their assets from, such as a shop's image CDN or its consent provider. The
// browser never reaches one: its proxy passes the session's sites only, so a
// WebSocket, an event stream, a worker's request or anything else the browser
// sends to a page host is refused at CONNECT. A page's asset request the
// browser pauses (Fetch) to a page host, a GET or HEAD of an image, script,
// style, font, media, text track or the page's own read, is fetched by the
// worker itself, with no cookie, no body and no referrer, through a proxy of
// its own that reaches public addresses only, and handed to the page
// (Fetch.fulfillRequest). Any other request to one is failed. So only the
// worker's own GET or HEAD ever reaches a page host.

// maxPageHosts bounds a session's page hosts.
const maxPageHosts = 40

// pageHosts checks a session's page hosts: host names (browser.CheckSite),
// none of them one of its sites already, at most maxPageHosts. Nil when
// there are none.
func pageHosts(hosts, sites []string) ([]string, error) {
	if len(hosts) == 0 {
		return nil, nil
	}
	if len(hosts) > maxPageHosts {
		return nil, errors.New("too many page hosts")
	}
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if err := browser.CheckSite(h); err != nil {
			return nil, errors.New("page host: " + err.Error())
		}
		if listed(h, sites) || slices.Contains(out, h) {
			continue
		}
		out = append(out, h)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// assetTypes are the request kinds a page host serves (CDP's
// Network.ResourceType): a page's assets and its own reads.
var assetTypes = map[string]bool{
	"Image": true, "Script": true, "Stylesheet": true, "Font": true, "Media": true, "TextTrack": true,
	"XHR": true, "Fetch": true,
}

// streams says the request asks for an event stream (EventSource, which
// Chrome pauses as XHR): a stream isn't a file, so it's never fetched.
func streams(headers map[string]string) bool {
	for k, v := range headers {
		if strings.EqualFold(k, "Accept") && strings.Contains(strings.ToLower(v), "text/event-stream") {
			return true
		}
	}
	return false
}

// asAsset says a request to a page host may go: a GET or HEAD of an asset.
func asAsset(method, kind string) bool {
	return (method == "GET" || method == "HEAD") && assetTypes[kind]
}

// noServiceWorkerHere: no page of a session with page hosts, or with an
// agent, registers a service worker, whose own requests no interception
// sees (so they'd go unsigned, and past a view act's fence). It's taken
// from the prototype as well as the instance, so a page can't reach the
// original through ServiceWorkerContainer.prototype.
const noServiceWorkerHere = `(() => {
  const no = {value: () => Promise.reject(new Error("no service workers here")), configurable: false, writable: false};
  try { if (globalThis.ServiceWorkerContainer) Object.defineProperty(ServiceWorkerContainer.prototype, "register", no); } catch (e) {}
  try { if (navigator.serviceWorker) Object.defineProperty(navigator.serviceWorker, "register", no); } catch (e) {}
})();`

// assetFetch is the worker's own fetch of page-host assets: a proxy on
// loopback that reaches the page hosts only, by public address only, and a
// client through it.
type assetFetch struct {
	proxy  *Proxy
	client *http.Client
	// agent signs each fetch, as the browser's requests are signed.
	agent *Agent
	// gpc sends Sec-GPC: 1 on each fetch, as the session's tabs do.
	gpc bool
	// slots bounds the fetches at once; waiting, those queued for a slot;
	// spent, the bytes the session's fetches took.
	slots   chan struct{}
	waiting atomic.Int64
	spent   atomic.Int64
}

// One session's page-host fetches are bounded: maxAsset bytes and assetWait
// each, assetSlots at once with at most assetQueue waiting for a slot, and
// assetBudget bytes in all. A fetch past any of them is failed, never sent:
// a page firing hundreds of requests at a page host holds neither the
// worker's memory nor a burst from its address.
var (
	maxAsset    = 8 << 20
	assetSlots  = 8
	assetQueue  = 64
	assetBudget = int64(64 << 20)
)

const assetWait = 15 * time.Second

// errAssetBound: a fetch past the session's bounds.
var errAssetBound = errors.New("past the session's page-host bounds")

func (s *session) startAssetFetch(l *Local) error {
	p := &Proxy{Sites: s.assets, AllowLocal: l.AllowLocal, Map: l.Map, Logger: l.Logger, Resolve: l.Resolve}
	addr, err := p.Start()
	if err != nil {
		return err
	}
	via, _ := url.Parse("http://" + addr)
	tr := &http.Transport{Proxy: http.ProxyURL(via), ResponseHeaderTimeout: assetWait, DisableKeepAlives: false, MaxIdleConnsPerHost: 4}
	if l.AllowLocal {
		// Tests' TLS servers only: the browser itself ignores certificate
		// errors there too (launch).
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
	}
	s.fetch = &assetFetch{proxy: p, agent: l.Agent, gpc: s.gpc, slots: make(chan struct{}, assetSlots), client: &http.Client{Transport: tr, Timeout: assetWait,
		// A redirect is followed only to a page host, never elsewhere.
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 3 || !slices.Contains(s.assets, strings.ToLower(r.URL.Hostname())) || r.URL.Scheme != "https" {
				return errors.New("an asset's redirect leaves the page hosts")
			}
			return nil
		}}}
	return nil
}

func (f *assetFetch) close() {
	f.client.CloseIdleConnections()
	_ = f.proxy.Close()
}

// assetHeaders are the request headers an asset fetch carries: what a CDN
// needs to answer (the type, the language, the browser, CORS's origin, a
// range), never a cookie, an authorization or the page's address.
var assetHeaders = []string{"Accept", "Accept-Language", "User-Agent", "Origin", "Range", "If-None-Match", "If-Modified-Since"}

// get fetches one asset as the browser asked for it, within the session's
// bounds.
func (f *assetFetch) get(ctx context.Context, method, u string, headers map[string]string) (int, []map[string]string, []byte, error) {
	if f.spent.Load() >= assetBudget {
		return 0, nil, nil, errAssetBound
	}
	// A free slot is taken at once; only a fetch that finds none waits, and
	// is counted as waiting, so the queue bounds exactly those.
	select {
	case f.slots <- struct{}{}:
	default:
		if f.waiting.Add(1) > int64(assetQueue) {
			f.waiting.Add(-1)
			return 0, nil, nil, errAssetBound
		}
		select {
		case f.slots <- struct{}{}:
			f.waiting.Add(-1)
		case <-ctx.Done():
			f.waiting.Add(-1)
			return 0, nil, nil, ctx.Err()
		}
	}
	defer func() { <-f.slots }()
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	for _, h := range assetHeaders {
		for k, v := range headers {
			if strings.EqualFold(k, h) {
				req.Header.Set(h, v)
			}
		}
	}
	if f.gpc {
		req.Header.Set("Sec-GPC", "1")
	}
	// The worker's own fetch says who it is, as the browser's requests do.
	if f.agent != nil {
		for k, v := range f.agent.Signer.Request(webbotauth.Authority(req.URL.Scheme, req.URL.Host)) {
			req.Header.Set(k, v)
		}
	}
	res, err := f.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, int64(maxAsset)+1))
	f.spent.Add(int64(len(body)))
	if err != nil {
		return 0, nil, nil, err
	}
	if len(body) > maxAsset {
		return 0, nil, nil, errors.New("the asset is larger than the cap")
	}
	if f.spent.Load() > assetBudget {
		return 0, nil, nil, errAssetBound
	}
	var out []map[string]string
	for k, vs := range res.Header {
		// Nothing the page host says sets state in the browser.
		if strings.EqualFold(k, "Set-Cookie") || strings.EqualFold(k, "Content-Length") || strings.EqualFold(k, "Transfer-Encoding") {
			continue
		}
		for _, v := range vs {
			out = append(out, map[string]string{"name": k, "value": v})
		}
	}
	return res.StatusCode, out, body, nil
}

// holdAssets puts the session's page under assetsOnly before anything loads.
func (s *session) holdAssets(ctx context.Context) error {
	if err := s.c.call(ctx, s.sid, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": noServiceWorkerHere}, nil); err != nil {
		return err
	}
	if err := s.c.call(ctx, s.sid, "Network.setBypassServiceWorker", map[string]any{"bypass": true}, nil); err != nil {
		return err
	}
	s.c.handle(s.assetsOnly)
	return s.c.call(ctx, s.sid, "Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": "*", "requestStage": "Request"}}}, nil)
}

// assetPaused is the part of Fetch.requestPaused assetsOnly reads.
type assetPaused struct {
	RequestID    string `json:"requestId"`
	ResourceType string `json:"resourceType"`
	FrameID      string `json:"frameId"`
	Request      struct {
		URL         string            `json:"url"`
		Method      string            `json:"method"`
		Headers     map[string]string `json:"headers"`
		HasPostData bool              `json:"hasPostData"`
		// The body, as the pause gives it: a held send's (hold.go).
		PostData        string `json:"postData"`
		PostDataEntries []struct {
			Bytes string `json:"bytes"`
		} `json:"postDataEntries"`
	} `json:"request"`
}

// assetsOnly answers each request a session's frames pause: one to a page
// host is fetched by the worker and handed over when it's an asset
// (asAsset), and failed otherwise; every other goes on, and the browser's
// proxy holds it to the session's sites.
func (s *session) assetsOnly(m cdpMessage) {
	if m.Method != "Fetch.requestPaused" {
		return
	}
	var p assetPaused
	if json.Unmarshal(m.Params, &p) != nil || p.RequestID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), assetWait+5*time.Second)
	defer cancel()
	host, https := "", false
	if u, err := url.Parse(p.Request.URL); err == nil {
		host, https = strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), u.Scheme == "https"
	}
	if !slices.Contains(s.assets, host) || listed(host, s.sites) {
		s.goOn(ctx, m.SessionID, p)
		return
	}
	// The worker fetches a page host's file itself, past the proxy that a
	// rest shuts.
	if s.rest.resting() {
		s.abortAtRest(m.SessionID, p.RequestID)
		return
	}
	s.fence.seen()
	fail := func(why string) {
		s.blocked.Add(1)
		s.log().Info("page host refused", slog.String("host", host), slog.String("method", p.Request.Method), slog.String("type", p.ResourceType), slog.String("why", why))
		_ = s.c.call(ctx, m.SessionID, "Fetch.failRequest", map[string]any{"requestId": p.RequestID, "errorReason": "BlockedByClient"}, nil)
	}
	// A send to a page host is the send fence's, and a step's answer.
	if s.fence.blocks(p.Request.Method, p.Request.URL, p.Request.HasPostData, p.Request.Headers) {
		fail("a send")
		return
	}
	if !https || !asAsset(p.Request.Method, p.ResourceType) || streams(p.Request.Headers) || s.fetch == nil {
		fail("not an asset")
		return
	}
	code, headers, body, err := s.fetch.get(ctx, p.Request.Method, p.Request.URL, p.Request.Headers)
	if err != nil || code < 200 || code > 599 {
		fail("the fetch failed")
		return
	}
	in := map[string]any{"requestId": p.RequestID, "responseCode": code, "responseHeaders": headers}
	if p.Request.Method != "HEAD" {
		in["body"] = base64.StdEncoding.EncodeToString(body)
	}
	_ = s.c.call(ctx, m.SessionID, "Fetch.fulfillRequest", in, nil)
}

// assetsTarget puts a child frame under the same rule before it runs; one
// that can't be is closed. A worker has no Fetch domain: it runs as it is,
// and its requests to a page host are refused by the browser's proxy, which
// passes none.
func (s *session) assetsTarget(ctx context.Context, p attachedTarget) bool {
	if p.TargetInfo.Type != "iframe" && p.TargetInfo.Type != "page" {
		return true
	}
	err := s.c.call(ctx, p.SessionID, "Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": "*", "requestStage": "Request"}}}, nil)
	if err == nil {
		err = s.c.call(ctx, p.SessionID, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": noServiceWorkerHere}, nil)
	}
	if err == nil {
		return true
	}
	s.log().Warn("a child frame couldn't be held to page assets: closed", slog.String("target", p.TargetInfo.TargetID), logerr.Err(err))
	if err := s.c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": p.TargetInfo.TargetID}, nil); err != nil {
		_ = s.c.call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": p.SessionID}, nil)
	}
	return false
}
