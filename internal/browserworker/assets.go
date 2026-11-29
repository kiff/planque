package browserworker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// A site's page hosts (browser.Start.PageHosts): the hosts its pages load
// their assets from, such as a shop's image CDN or its consent provider.
// The proxy reaches them by host, exactly; it can't see what a request is,
// so the session's browser holds every request to one to a page's asset
// before it leaves: a GET or HEAD of an image, script, style, font, media,
// text track or a page's own read (fetch, XHR). A page (top-level or a
// frame), a form post, a beacon, a ping, anything sent and anything else
// is failed, never sent. Each frame and worker is held the same way before
// it runs, or closed; no service worker is registered, and the page's
// requests bypass any, so none goes out unseen.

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

// asAsset says a request to a page host may go: a GET or HEAD of an asset.
func asAsset(method, kind string) bool {
	return (method == "GET" || method == "HEAD") && assetTypes[kind]
}

// noServiceWorkerHere: no page of a session with page hosts registers a
// service worker, whose own requests no interception sees.
const noServiceWorkerHere = `(() => {
  try { if (navigator.serviceWorker) Object.defineProperty(navigator.serviceWorker, "register", {value: () => Promise.reject(new Error("no service workers here")), configurable: false}); } catch (e) {}
})();`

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
	Request      struct {
		URL    string `json:"url"`
		Method string `json:"method"`
	} `json:"request"`
}

// assetsOnly answers each request a session's targets pause: one to a page
// host goes on only as an asset (asAsset); every other goes on, and the
// proxy holds it to the session's sites.
func (s *session) assetsOnly(m cdpMessage) {
	if m.Method != "Fetch.requestPaused" {
		return
	}
	var p assetPaused
	if json.Unmarshal(m.Params, &p) != nil || p.RequestID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host := ""
	if u, err := url.Parse(p.Request.URL); err == nil {
		host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	}
	if !slices.Contains(s.assets, host) || listed(host, s.sites) || asAsset(p.Request.Method, p.ResourceType) {
		_ = s.c.call(ctx, m.SessionID, "Fetch.continueRequest", map[string]any{"requestId": p.RequestID}, nil)
		return
	}
	s.blocked.Add(1)
	s.log().Info("page host refused", slog.String("host", host), slog.String("method", p.Request.Method), slog.String("type", p.ResourceType))
	_ = s.c.call(ctx, m.SessionID, "Fetch.failRequest", map[string]any{"requestId": p.RequestID, "errorReason": "BlockedByClient"}, nil)
}

// assetsTarget puts a child target (a frame, a worker) under the same rule
// before it runs. One that can't be is closed, never run.
func (s *session) assetsTarget(ctx context.Context, p attachedTarget) bool {
	err := s.c.call(ctx, p.SessionID, "Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": "*", "requestStage": "Request"}}}, nil)
	if err == nil && (p.TargetInfo.Type == "iframe" || p.TargetInfo.Type == "page") {
		err = s.c.call(ctx, p.SessionID, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": noServiceWorkerHere}, nil)
	}
	if err == nil {
		return true
	}
	s.log().Warn("a child target couldn't be held to page assets: closed, never run", slog.String("target", p.TargetInfo.TargetID), slog.String("type", p.TargetInfo.Type), slog.String("err", err.Error()))
	if err := s.c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": p.TargetInfo.TargetID}, nil); err != nil {
		_ = s.c.call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": p.SessionID}, nil)
	}
	return false
}
