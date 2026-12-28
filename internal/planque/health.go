package planque

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// The sign-in health check: to warn the owner before a saved sign-in in the
// hosted browser stops working, planque says for each site what it saw by
// itself, on any site alike. Three things tell it, and none opens a page:
//   - the person signed in there: they ended their own sign-in view, or a
//     sign-in handed to them, on a page of the site that asks for no password;
//   - the sign-in's own end, as the site set it on its cookies;
//   - a page a taf opened for its job was sent on to one asking for a
//     password (sentToSignIn).
//
// It keeps times alone: never an address, a cookie's name or value, or
// anything of a page. A signed-out verdict is for the owner's own step
// ("Your turn"); planque never signs in.

// siteSignedOut is the reason KIFF is told: a site's saved sign-in ended, in
// the hosted browser.
const siteSignedOut = "site_signed_out"

// healthHold is how long a page sent on to a sign-in holds a taf's firings.
// Some sites ask a signed-in person for the password again before one page,
// which looks the same: after this, a firing goes and its run finds out.
const healthHold = 24 * time.Hour

// The verdicts on a site's sign-in.
const (
	healthSignedIn  = "signed_in"
	healthSignedOut = "signed_out"
	healthUnknown   = "unknown"
)

func skHealth(grant, site string) string { return "HEALTH#" + grant + "#" + site }

// siteSignIn is what a saved state says of one site's sign-in, in the clear
// beside the sealed state (browserStateRecord.Sites) so an answer never
// opens it.
type siteSignIn struct {
	// SignedInAt is when the person last signed in there. Zero when they
	// never did.
	SignedInAt time.Time `json:"signed_in_at,omitzero"`
	// Cookies: the state holds cookies the site reads. Session: one of them
	// has no end of its own. EndsAt is the latest end among the others.
	Cookies bool      `json:"cookies,omitempty"`
	Session bool      `json:"session,omitempty"`
	EndsAt  time.Time `json:"ends_at,omitzero"`
	// GoneAt is when the person's sign-in was seen to have ended: a session
	// left none of its cookies there (the site took them back), or one began
	// after each had passed its end. It stands until the person signs in
	// again, whatever cookies the site gives since.
	GoneAt time.Time `json:"gone_at,omitzero"`
}

// sitesSignedIn is what state says of each of g's sites, carrying on what
// the record it replaces said (before). signedIn is the site the person
// signed in to in the session that ends, or "".
func sitesSignedIn(g *Grant, state []byte, before map[string]siteSignIn, signedIn string, now time.Time) map[string]siteSignIn {
	if g.Request.Browser == nil {
		return nil
	}
	now = now.UTC()
	out := make(map[string]siteSignIn, len(g.Request.Browser.Sites))
	for _, site := range g.Request.Browser.Sites {
		was := before[site]
		is := siteCookies(state, site)
		is.SignedInAt, is.GoneAt = was.SignedInAt, was.GoneAt
		switch {
		case site == signedIn:
			is.SignedInAt, is.GoneAt = now, time.Time{}
		case is.SignedInAt.IsZero() || !is.GoneAt.IsZero():
		case !was.ended(now).IsZero():
			// It had ended before this session: what the visit left there is
			// what anybody gets, and only the person's own step signs in.
			is.GoneAt = was.ended(now)
		case was.Cookies && !is.Cookies:
			is.GoneAt = now
		}
		out[site] = is
	}
	return out
}

// siteCookies reads state's cookies that site is sent: whether there are
// any, whether one is a session cookie, and the latest end the others have.
// Never a cookie's name or value.
func siteCookies(state []byte, site string) (is siteSignIn) {
	var st struct {
		Cookies []struct {
			Domain  string  `json:"domain"`
			Expires float64 `json:"expires"`
		} `json:"cookies"`
	}
	if len(state) == 0 || json.Unmarshal(state, &st) != nil {
		return is
	}
	site = strings.ToLower(site)
	var end float64
	for _, c := range st.Cookies {
		d := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
		if d == "" || (site != d && !strings.HasSuffix(site, "."+d) && !strings.HasSuffix(d, "."+site)) {
			continue
		}
		is.Cookies = true
		if c.Expires <= 0 {
			is.Session = true
			continue
		}
		end = max(end, c.Expires)
	}
	if end > 0 {
		is.EndsAt = time.Unix(int64(end), 0).UTC()
	}
	return is
}

// ended is when the site's own sign-in ended, or zero while it may hold: its
// cookies are gone, or each of them has passed the end the site gave it.
func (is siteSignIn) ended(now time.Time) time.Time {
	switch {
	case !is.GoneAt.IsZero():
		return is.GoneAt
	case is.Cookies && !is.Session && !is.EndsAt.IsZero() && !is.EndsAt.After(now):
		return is.EndsAt
	}
	return time.Time{}
}

// healthRecord is a page of the site that sent a taf to a sign-in.
type healthRecord struct {
	SignedOutAt time.Time `json:"signed_out_at"`
	// LetGo: a firing went once healthHold had passed. Nobody knows since
	// whether the sign-in holds, until a page says so again.
	LetGo bool `json:"let_go,omitempty"`
	// ToldFor is the end KIFF was last told of, so a person hears of one once.
	ToldFor time.Time `json:"told_for,omitzero"`
}

// healthSite is one site's answer. Kept says whether the person has signed
// in there: false when nobody did, so there's nothing to sign in to again,
// and absent when planque can't tell (a state sealed before it was kept).
// CheckedAt is when the verdict was seen, ExpiresAt when the sign-in ends as
// the site set it.
type healthSite struct {
	Site      string     `json:"site"`
	Verdict   string     `json:"verdict"`
	Kept      *bool      `json:"kept,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// grantHealth answers GET (what's known) and POST (may a run begin on it)
// /v1/accounts/{tenant}/grants/{id}/health, with the account's key, for a
// hosted-browser connection on an account the hosted browser is offered to.
// Neither opens a page.
func (s *Server) grantHealth(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	switch {
	case g.Request.Kind != KindBrowser || chromeGrant(g) || g.Request.Browser == nil:
		writeErr(w, http.StatusBadRequest, "only a hosted-browser connection has sign-in checks")
		return
	case !s.browserOnFor(tenant):
		writeErr(w, http.StatusForbidden, "planque's hosted browser isn't offered to this account")
		return
	}
	firing := r.Method == http.MethodPost
	// A connection's sign-in health is for the taf the connection is for, or
	// the agent that asked for it: another taf's key of the account never
	// learns whether that sign-in holds. A person's own session on the
	// account (no agent) reads it, as it reads /connections, for what the
	// owner sees; it asks for no run.
	own := me.AgentID != "" && (me.AgentID == g.Request.Agent || me.AgentID == g.Request.AskedBy)
	person := me.AgentID == ""
	if !own && !(person && !firing) {
		writeErr(w, http.StatusForbidden, "only the taf this connection is for, or the agent that asked for it, asks for its sign-in check; another taf reads none")
		return
	}
	var rec browserStateRecord
	if _, err := getDoc(r.Context(), s.KV, tenantPK(g.Tenant), skBrowserState(g.ID), &rec); err != nil && !errors.Is(err, errNotFound) {
		s.fail(w, r, err)
		return
	}
	out := make([]healthSite, 0, len(g.Request.Browser.Sites))
	for _, site := range g.Request.Browser.Sites {
		out = append(out, s.siteHealth(r.Context(), g, site, rec, firing))
	}
	writeJSON(w, http.StatusOK, map[string]any{"grant": g.ID, "sites": out})
}

// siteHealth is one site's answer from what's kept. For a firing, a sign-in
// seen to have ended more than healthHold ago is unknown, and so is one
// nobody could be told of: the run goes, and what its pages do is the news.
func (s *Server) siteHealth(ctx context.Context, g *Grant, site string, rec browserStateRecord, firing bool) healthSite {
	out := healthSite{Site: site, Verdict: healthUnknown}
	yes, no := true, false
	is, said := rec.Sites[site]
	switch {
	case len(rec.Sealed) == 0:
		out.Kept = &no
	case !is.SignedInAt.IsZero():
		out.Kept = &yes
	case said && (!is.Cookies || rec.readSession() == readNone):
		out.Kept = &no
	}
	if out.Kept == nil || !*out.Kept {
		return out
	}
	now := s.now().UTC()
	seen := func(verdict string, at time.Time) healthSite {
		if verdict == healthSignedOut && firing && (!now.Before(at.Add(healthHold)) || !s.heldIsTold(ctx, g, site, at)) {
			return out
		}
		out.Verdict, out.CheckedAt = verdict, &at
		return out
	}
	if at := is.ended(now); !at.IsZero() {
		return seen(healthSignedOut, at)
	}
	if !is.EndsAt.IsZero() {
		out.ExpiresAt = &is.EndsAt
	}
	var sent healthRecord
	it, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skHealth(g.ID, site), &sent)
	switch {
	case err != nil && !errors.Is(err, errNotFound):
		s.log().WarnContext(ctx, "sign-in health not read", slog.String("grant", g.ID), slog.String("site", site), logerr.Err(err))
		return out
	case err != nil || !sent.SignedOutAt.After(is.SignedInAt):
		return seen(healthSignedIn, is.SignedInAt)
	case sent.LetGo:
		return out
	}
	if firing && !now.Before(sent.SignedOutAt.Add(healthHold)) {
		// This firing goes. Over the version read, so a page that sends a taf
		// to a sign-in meanwhile stands.
		sent.LetGo = true
		ver := it.Ver
		it.Ver++
		if err := putDoc(ctx, s.KV, it, sent, store.Cond{Ver: &ver}); err != nil && !errors.Is(err, store.ErrCondition) {
			s.log().WarnContext(ctx, "sign-in health not kept", slog.String("grant", g.ID), slog.String("site", site), logerr.Err(err))
		}
	}
	return seen(healthSignedOut, sent.SignedOutAt)
}

// heldIsTold says that KIFF has taken the news of g's sign-in at site, ended
// at at, for the people who see the taf: told now, unless it was before. A
// run held without a word is a job lost, so none is held where it's false.
func (s *Server) heldIsTold(ctx context.Context, g *Grant, site string, at time.Time) bool {
	ctx = context.WithoutCancel(ctx)
	var rec healthRecord
	it, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skHealth(g.ID, site), &rec)
	ver := it.Ver
	cond := store.Cond{Ver: &ver}
	switch {
	case errors.Is(err, errNotFound):
		it, cond = store.Item{PK: tenantPK(g.Tenant), SK: skHealth(g.ID, site)}, store.Cond{NotExists: true}
	case err != nil:
		s.log().WarnContext(ctx, "sign-in health not read", slog.String("grant", g.ID), slog.String("site", site), logerr.Err(err))
		return false
	case rec.ToldFor.Equal(at):
		return true
	}
	if err := s.tellKIFF(ctx, g, site, siteSignedOut, at); err != nil {
		s.log().WarnContext(ctx, "a site's sign-out not told to KIFF, so no run is held", slog.String("grant", g.ID), slog.String("site", site), logerr.Err(err))
		return false
	}
	it.Ver++
	rec.ToldFor = at
	if err := putDoc(ctx, s.KV, it, rec, cond); err != nil && !errors.Is(err, store.ErrCondition) {
		s.log().WarnContext(ctx, "sign-in health not kept", slog.String("grant", g.ID), slog.String("site", site), logerr.Err(err))
	}
	return true
}

// noteSentToSignIn keeps that a page a taf opened at asked was sent on to a
// sign-in (page), for the site's health.
func (s *Server) noteSentToSignIn(ctx context.Context, g *Grant, asked string, page browser.Page) {
	site := siteIn(g, page.URL)
	if site == "" || site != siteIn(g, asked) || !sentToSignIn(asked, page) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	pk, sk := tenantPK(g.Tenant), skHealth(g.ID, site)
	it := store.Item{PK: pk, SK: sk, Ver: 1}
	if cur, ok, err := s.KV.Get(ctx, pk, sk); err == nil && ok {
		it.Ver = cur.Ver + 1
	}
	if err := putDoc(ctx, s.KV, it, healthRecord{SignedOutAt: s.now().UTC()}, store.Cond{}); err != nil {
		s.log().WarnContext(ctx, "sign-in health not kept", slog.String("grant", g.ID), slog.String("site", site), logerr.Err(err))
		return
	}
	s.log().InfoContext(ctx, "a site sent a taf to its sign-in", slog.String("grant", g.ID), slog.String("site", site))
}

// sentToSignIn says the site answered the page asked for with another one
// that asks for a password. A password field on the page asked for says
// nothing: a site's own page can have one beside what it shows everybody.
// Nor does the same page under another address (a language put before it, or
// a site's front page wherever it lies).
func sentToSignIn(asked string, page browser.Page) bool {
	if !asksPassword(page) {
		return false
	}
	from, err1 := url.Parse(asked)
	to, err2 := url.Parse(page.URL)
	if err1 != nil || err2 != nil {
		return false
	}
	return !strings.HasSuffix(strings.TrimSuffix(to.Path, "/"), strings.TrimSuffix(from.Path, "/"))
}

// asksPassword says the page shows a password field.
func asksPassword(page browser.Page) bool {
	return slices.ContainsFunc(page.Fields, func(f browser.Field) bool { return f.Kind == "password" })
}

// signedInAt is the site of g the person signed in to when they ended a view
// on page: none while the page still asks for a password.
func signedInAt(g *Grant, page browser.Page) string {
	if asksPassword(page) {
		return ""
	}
	return siteIn(g, page.URL)
}

// siteIn is the one of g's sites that raw is on, the nearest when two hold
// it, or "".
func siteIn(g *Grant, raw string) string {
	if g.Request.Browser == nil {
		return ""
	}
	host, on := browser.Site(raw), ""
	for _, site := range g.Request.Browser.Sites {
		if (host == site || strings.HasSuffix(host, "."+site)) && len(site) > len(on) {
			on = site
		}
	}
	return on
}
