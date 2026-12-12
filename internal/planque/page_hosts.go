package planque

import (
	"bufio"
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/browser"
)

// Page hosts: the hosts a site's pages load their assets from, such as a
// shop's image CDN or its consent provider. The hosted browser reaches a
// grant's sites only, so a page whose products or consent banner come from
// another host loaded empty (Otto's search, 29 Nov). page_hosts.txt is the
// reviewed list, by site; a hosted grant's request carries its sites'
// entries, set by planque when it's asked (never by the ask), so the
// owner's words name them and the phone signs them. The worker reaches them
// for a page's assets only (browserworker's assets.go): a GET or HEAD of an
// image, script, style, font or a page's own read; never a page, a frame, a
// form post or anything sent, so never a navigation, an act or a pay.
//
// What goes in the list: a shop's own asset CDN and its consent provider,
// each an exact host. Never a bot check or captcha (none is ever worked
// around), analytics or ads, a shared cloud name, or a host a page computes.

//go:embed page_hosts.txt
var pageHostsTXT string

// pageHostList is page_hosts.txt read: site → its page hosts.
var pageHostList = mustPageHosts(pageHostsTXT)

func mustPageHosts(txt string) map[string][]string {
	m, err := pageHostsFrom(txt)
	if err != nil {
		panic("page_hosts.txt: " + err.Error())
	}
	return m
}

// botCheckHosts are hosts of bot checks and captchas: never a page host,
// whatever a page loads from them.
var botCheckHosts = append(browser.ChallengeHosts(), "www.recaptcha.net", "geo.captcha-delivery.com", "js.datadome.co", "token.awswaf.com")

// maxPageHostsPerSite bounds one site's entry.
const maxPageHostsPerSite = 12

// pageHostsFrom reads a page-hosts list: one site per line, then its hosts,
// separated by spaces; # starts a comment. Each name is a host name, never
// a public suffix, a shared host or a parent of one, a bot check, or one of
// the line's own site.
func pageHostsFrom(txt string) (map[string][]string, error) {
	out := map[string][]string{}
	sc := bufio.NewScanner(strings.NewReader(txt))
	n := 0
	for sc.Scan() {
		n++
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(strings.ToLower(line))
		if len(f) == 0 {
			continue
		}
		site, hosts := f[0], f[1:]
		if err := browser.CheckSite(site); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if _, dup := out[site]; dup {
			return nil, fmt.Errorf("line %d: %s is listed twice", n, site)
		}
		if len(hosts) == 0 || len(hosts) > maxPageHostsPerSite {
			return nil, fmt.Errorf("line %d: %s takes 1 to %d page hosts", n, site, maxPageHostsPerSite)
		}
		for _, h := range hosts {
			if err := pageHostRefusal(site, h); err != "" {
				return nil, fmt.Errorf("line %d: %s", n, err)
			}
		}
		out[site] = slices.Compact(slices.Sorted(slices.Values(hosts)))
	}
	return out, sc.Err()
}

// pageHostRefusal says why h can't be a page host of site, or "".
func pageHostRefusal(site, h string) string {
	if err := browser.CheckSite(h); err != nil {
		return err.Error()
	}
	if h == site || strings.HasSuffix(h, "."+site) {
		return h + " is the site's own: it needs no entry"
	}
	if isPublicSuffix(h) || sharedShopHost(h) || slices.Contains(sharedCloudHosts, h) || sharedUnder(h) != "" || deepTenantRefusal(h) != "" {
		return h + " is a suffix many sites share, or a parent of one: a page host is one exact host"
	}
	for _, b := range botCheckHosts {
		if h == b || strings.HasSuffix(h, "."+b) {
			return h + " serves a bot check or a captcha, which a taf never works around"
		}
	}
	return ""
}

// pageHostsOf is the page hosts the list gives a grant's sites: a site's
// entry, or its parent's (www.otto.de takes otto.de's). Nil when none.
func pageHostsOf(sites []string) []string {
	var out []string
	for _, s := range sites {
		s = browser.SiteHost(s)
		for site, hosts := range pageHostList {
			if s == site || strings.HasSuffix(s, "."+site) {
				out = append(out, hosts...)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return slices.Compact(slices.Sorted(slices.Values(out)))
}

// pageHostsFor is the page hosts a session of g reaches: those its owner
// approved that the list still gives (a host taken off the list stops at
// once, without asking again), and only on a worker known to take them
// (contract 3; one whose contract can't be read gets none). Nil for the
// owner's Chrome, which loads pages as the owner does.
// submitsFor is the reviewed rows a grant's hosted session starts with
// (Server.BrowserSubmits), given only to a worker known to take them (its
// contract is browser.FenceContract or later): an older one refuses the
// field, and one that can't be read is never sent it.
func (s *Server) submitsFor(ctx context.Context, g *Grant) []browser.SubmitRow {
	if s.BrowserSubmits == nil {
		return nil
	}
	rows := s.BrowserSubmits(ctx, g)
	if len(rows) == 0 {
		return nil
	}
	if _, reads := s.Browser.(contractReader); reads {
		if state, n := s.workerState(ctx); state != workerCurrent || n < browser.FenceContract {
			s.log().InfoContext(ctx, "reviewed sends left out: the browser worker isn't known to take them", slog.String("grant", g.ID), slog.String("worker", state), slog.Int("worker_contract", n))
			return nil
		}
	}
	return rows
}

func (s *Server) pageHostsFor(ctx context.Context, g *Grant) []string {
	b := g.Request.Browser
	if b == nil || b.Driver != "" || len(b.PageHosts) == 0 {
		return nil
	}
	listed := pageHostsOf(b.Sites)
	var out []string
	for _, h := range b.PageHosts {
		if slices.Contains(listed, h) {
			out = append(out, h)
		}
	}
	if len(out) == 0 {
		return nil
	}
	// Only to a worker known to take them: an older one refuses the field, and
	// one that can't be read is never sent it.
	if _, reads := s.Browser.(contractReader); reads {
		if state, n := s.workerState(ctx); state != workerCurrent || n < 3 {
			s.log().InfoContext(ctx, "page hosts left out: the browser worker isn't known to take them", slog.String("grant", g.ID), slog.String("worker", state), slog.Int("worker_contract", n))
			return nil
		}
	}
	return out
}
