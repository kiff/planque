package planque

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/words"
)

// sitesChangeTTL is how long a new site list waits for the owner's
// signature: past it, it lapses and the grant keeps its list.
const sitesChangeTTL = 24 * time.Hour

// SitesChange is a new site list for a connected browser grant, asked for on
// the owner's phone and not yet signed. Only the sites are kept: the words
// and the digest the phone signs are made from them and the grant as it is
// when it's signed, so a change to the grant meanwhile changes the digest,
// and an old signature matches nothing.
type SitesChange struct {
	Sites []string `json:"sites"`
	// Acts are a full-scope grant's kinds of write per named site, as the
	// phone asked them ([{site, acts}]); a site left out is named for every
	// kind (chrome_full.go).
	Acts map[string][]string `json:"acts,omitempty"`
	By   time.Time           `json:"by"`
}

// pendingSites is g's site change waiting for a signature, or nil when
// there's none or it has lapsed.
func (s *Server) pendingSites(g *Grant) *SitesChange {
	if g.SitesChange == nil || !s.now().Before(g.SitesChange.By) {
		return nil
	}
	return g.SitesChange
}

// sitesChangeRefusal is why g's sites can't be changed in place, or "".
func sitesChangeRefusal(g *Grant) string {
	if g.Request.Browser == nil {
		return "this connection isn't a browser's"
	}
	if g.Status != StatusConnected {
		return "this grant is " + g.Status + ": only a connected browser's sites change in place"
	}
	return ""
}

// checkedSites is sites as a browser grant's ask takes them (browserAsk):
// lower case, each one a site, none twice, at least one and at most
// maxSites; msg says why not.
func checkedSites(in []string) ([]string, string) {
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if err := browser.CheckSite(s); err != nil {
			return nil, "sites: " + err.Error()
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, "sites is required: a browser reaches only the sites listed"
	}
	if len(out) > maxSites {
		return nil, fmt.Sprintf("sites lists at most %d sites", maxSites)
	}
	return out, ""
}

// sitesDiff says which sites going from was to now adds and removes, for a
// grant's events. A grant that listed none opened nothing (grantSitesRefusal),
// so its change is said to give it a list for the first time.
func sitesDiff(was, now []string) string {
	var added, removed []string
	for _, s := range now {
		if !slices.Contains(was, s) {
			added = append(added, s)
		}
	}
	for _, s := range was {
		if !slices.Contains(now, s) {
			removed = append(removed, s)
		}
	}
	var parts []string
	if len(was) == 0 {
		parts = append(parts, "it listed no site before")
	}
	if len(added) > 0 {
		parts = append(parts, "adds "+strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		parts = append(parts, "removes "+strings.Join(removed, ", "))
	}
	if len(parts) == 0 {
		return "the same sites"
	}
	return strings.Join(parts, "; ")
}

// withSites is g as it will be once sites replace its own: the same grant,
// tools and Card, with its request's sites (and the hosted browser's page
// hosts) and its words and digest made again. g itself is unchanged.
func withSites(g *Grant, sites []string, acts ...map[string][]string) *Grant {
	c := *g
	b := *g.Request.Browser
	b.Sites = slices.Clone(sites)
	if len(acts) > 0 {
		b.Acts = acts[0]
	}
	if b.Driver == "" {
		b.PageHosts = pageHostsOf(b.Sites)
	}
	c.Request.Browser = &b
	c.says(saidAsked)
	c.Digest, _ = digest(c.Request)
	return &c
}

// sitesOffer is what the owner's phone shows and signs for a site change:
// the grant's request as it will be, and its words in lang, whose digest_v 2
// the approval signs (digestV2 over lang, request and text).
func sitesOffer(c *Grant, change *SitesChange, lang string) (map[string]any, error) {
	request, err := json.Marshal(c.Request)
	if err != nil {
		return nil, err
	}
	lang, text := c.shown(lang)
	d, err := digestV2(request, lang, text)
	if err != nil {
		return nil, err
	}
	return map[string]any{"sites": change.Sites, "by": change.By, "request": json.RawMessage(request), "lang": lang, "text": text, "digest": d}, nil
}

// askSites is the owner's phone asking for a new site list on a connected
// browser grant: POST /v1/accounts/{t}/grants/{id}/sites {sites}, signed.
// Only a signed request from the owner's device starts one, never an
// agent's call or Coach's. Nothing changes yet: the grant keeps its sites
// and its Cards' tools until the owner signs the new list (approveSites),
// and an unsigned one lapses after sitesChangeTTL. A second ask replaces
// the first.
func (s *Server) askSites(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	var req struct {
		// Sites are each a site, or, for a full-scope grant, a named site
		// with its kinds of write ({site, acts}): the owner's one tap adds a
		// host this way, for the act it was held for.
		Sites []json.RawMessage `json:"sites"`
	}
	if err := decodeStrict(sr.body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	names, asked, msg := askedSites(req.Sites)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	sites, msg := checkedSites(names)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	acts, msg := checkedActs(asked, sites)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, strings.Replace(msg, "browser.acts", "sites' acts", 1))
		return
	}
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if why := sitesChangeRefusal(g); why != "" {
		writeErr(w, http.StatusConflict, why)
		return
	}
	if !chromeGrant(g) {
		for _, site := range sites {
			if why := browser.HostedClosed(site); why != "" {
				writeErr(w, http.StatusBadRequest, "sites: "+why)
				return
			}
		}
	}
	if fullScoped(g) && len(acts) != len(sites) {
		writeErr(w, http.StatusBadRequest, "this connection has no site list: name each of its sites with its kinds of write ({site, acts})")
		return
	}
	if len(acts) > 0 && !fullScoped(g) && !s.fullOffered(g) {
		writeErr(w, http.StatusBadRequest, "a site's acts go only with the owner's Chrome without a site list")
		return
	}
	if slices.Equal(sites, g.Request.Browser.Sites) && actsEqual(g.Request.Browser, withSites(g, sites, acts).Request.Browser) {
		writeErr(w, http.StatusConflict, "those are the sites this connection already has")
		return
	}
	change := &SitesChange{Sites: sites, Acts: acts, By: s.now().Add(sitesChangeTTL).UTC()}
	offer, err := sitesOffer(withSites(g, sites, acts), change, words.Pick("", r.Header.Get("Accept-Language")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g.SitesChange = change
	g.event(s.now(), fmt.Sprintf("a change to its sites was asked %s (%s); it keeps its own until that's signed", sr.approval.Who(), sitesDiff(g.Request.Browser.Sites, sites)))
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, offer)
}

// approveSites is the owner signing the new site list:
// POST /v1/accounts/{t}/grants/{id}/sites/approve {digest, chrome_sites_sig},
// signed. digest is the change's (sitesOffer), over the grant with the new
// sites and its words, so it covers the list. The owner's own Chrome also
// needs the phone's signature over the new sites for it
// (tafs-chrome/sites/v1 over {chrome_id, grant, sites}), as at approval.
// Then the sites replace the grant's own, in place: the same grant, tools
// and Card, so nothing that names its tools changes.
func (s *Server) approveSites(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	var req struct {
		Digest         string `json:"digest"`
		ChromeSitesSig string `json:"chrome_sites_sig,omitempty"`
		// ChromeScope "full": the phone's signature is v2, over the full
		// scope and the new named sites (chrome_full.go). A full-scope grant
		// changes its sites only with it.
		ChromeScope string `json:"chrome_scope,omitempty"`
	}
	if err := decodeStrict(sr.body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if why := sitesChangeRefusal(g); why != "" {
		writeErr(w, http.StatusConflict, why)
		return
	}
	change := s.pendingSites(g)
	if change == nil {
		writeErr(w, http.StatusConflict, "no new site list is waiting to be signed: nothing changed")
		return
	}
	c := withSites(g, change.Sites, change.Acts)
	lang, text, ok := c.signed(req.Digest)
	if !ok {
		writeErr(w, http.StatusConflict, "the signed digest is not this site change's: nothing changed")
		return
	}
	// A site change widens what a connected grant reaches, so it's signed over
	// the words the phone showed (sitesOffer's digest_v 2), never over the
	// request alone: a signature with no words (v1) proves nobody read them.
	if text == "" {
		writeErr(w, http.StatusConflict, "a site change is signed over the words shown with it (digest_v 2), not over the request alone: nothing changed")
		return
	}
	b := g.Request.Browser
	if b.Driver == DriverExtension || req.ChromeSitesSig != "" {
		if msg := s.chromeApprovable(r.Context(), c, req.ChromeSitesSig); msg != "" {
			writeErr(w, http.StatusConflict, strings.Replace(msg, "nothing was granted", "nothing changed", 1))
			return
		}
	}
	if fullScoped(g) && req.ChromeScope != chromeScopeFull {
		writeErr(w, http.StatusConflict, "this connection has no site list: its sites change only with chrome_scope full and the phone's v2 signature, nothing changed")
		return
	}
	if msg := s.chromeScopeRefusal(c, req.ChromeScope); msg != "" {
		writeErr(w, http.StatusConflict, strings.Replace(msg, "nothing was granted", "nothing changed", 1))
		return
	}
	diff := sitesDiff(b.Sites, c.Request.Browser.Sites)
	g.Request, g.Digest = c.Request, c.Digest
	g.says(saidAsked)
	// The name people read for it lists its sites (browserVendorName). The
	// profile KIFF holds, signed with KIFF's own digests, is kept as approved.
	g.VendorName = browserVendorName(g.Request.Browser)
	g.SitesChange = nil
	if g.Request.Browser.Driver == DriverExtension {
		g.ChromeSitesSig, g.ChromeSitesCarried, g.ChromeScope = req.ChromeSitesSig, "", req.ChromeScope
	}
	// The receipt of this change is its own: the grant's approval, which
	// holds the KIFF profile digests, is kept as signed.
	a := sr.approval
	a.Lang, a.Text = lang, text
	g.SitesApproval = &a
	g.event(s.now(), fmt.Sprintf("its sites changed %s (%s)", sr.approval.Who(), diff))
	if err := s.saveGrant(r.Context(), g); err != nil {
		s.fail(w, r, err)
		return
	}
	if g.Request.Browser.Driver == DriverExtension {
		s.tellChromes(r.Context(), g.Tenant, g.Request.Browser.Chrome)
	}
	writeJSON(w, http.StatusOK, s.view(r, g))
}
