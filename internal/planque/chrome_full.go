package planque

import (
	"bytes"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/browser"
)

// A paired Chrome with the owner's full scope (kiff/tafs docs/chrome.md,
// "Full scope"): no site list fences it. It opens and reads any public site
// but our own and sign-in or console pages, never, and the mail, files,
// messages, health, government and sensitive ones, which open only where the
// Card names them (browser.AllowedFull). A write-class act runs only on a named site, for
// the kinds of write named for it (Acts); anywhere else it's held for the
// owner's one tap, which is a site change they sign on the phone
// (askSites, approveSites). Only the owner's signed approval sets the
// scope (chrome_scope), only while PLANQUE_CHROME_FULL offers it, and the
// phone's signature over it is tafs-chrome/sites/v2 over
// {chrome_id, grant, scope, sites: [{site, acts}]}, which the extension
// checks with the phone key it pinned: planque relays it and can't widen it.
const chromeScopeFull = "full"

// The kinds of write a named site is named for, told from the page's
// markup, never its words (stepAct).
const (
	actSignIn = "sign_in"
	actSubmit = "submit"
	actUpload = "upload"
)

var allActs = []string{actSignIn, actSubmit, actUpload}

// CodeChromeFullOff: a call on a full-scope grant while PLANQUE_CHROME_FULL
// is off. Nothing runs: turning the switch off stops every full grant at its
// next call.
const CodeChromeFullOff = "chrome_full_off"

// namedSite is one of a full grant's named sites, as the phone signs it.
type namedSite struct {
	Site string   `json:"site"`
	Acts []string `json:"acts"`
}

// fullScoped says g is a grant in the owner's Chrome the owner approved with
// the full scope.
func fullScoped(g *Grant) bool {
	return chromeGrant(g) && g.ChromeScope == chromeScopeFull
}

// fullOffered says the full scope is on offer for g: PLANQUE_CHROME_FULL is
// on and g uses the owner's Chrome. The grant's view says so
// (chrome_scope_offered), so the phone knows to sign v2.
func (s *Server) fullOffered(g *Grant) bool {
	return s.ChromeFull && chromeGrant(g)
}

// actsOf is the kinds of write site is named for in b: those its ask or a
// site change gave, or every kind when none were given.
func actsOf(b *BrowserRequest, site string) []string {
	if acts, ok := b.Acts[site]; ok {
		return append([]string{}, acts...)
	}
	return slices.Clone(allActs)
}

// namedSites is b's named sites with their kinds of write, sorted by site:
// the list the phone signs under tafs-chrome/sites/v2.
func namedSites(b *BrowserRequest) []namedSite {
	out := make([]namedSite, 0, len(b.Sites))
	for _, s := range b.Sites {
		out = append(out, namedSite{Site: s, Acts: actsOf(b, s)})
	}
	slices.SortFunc(out, func(a, b namedSite) int { return strings.Compare(a.Site, b.Site) })
	return out
}

// checkedActs is acts as a grant keeps them: only for sites, each a sorted
// set of known kinds. An empty set names the site to read only (a mail,
// health or government site the job reads), never for every kind: a site
// left out of acts is the one named for every kind. msg says why not.
func checkedActs(in map[string][]string, sites []string) (map[string][]string, string) {
	if len(in) == 0 {
		return nil, ""
	}
	out := make(map[string][]string, len(in))
	for site, acts := range in {
		site = strings.ToLower(strings.TrimSpace(site))
		if !slices.Contains(sites, site) {
			return nil, "browser.acts names " + site + ", which isn't one of browser.sites"
		}
		kept := []string{}
		for _, a := range acts {
			if !slices.Contains(allActs, a) {
				return nil, "browser.acts for " + site + ": " + a + " isn't a kind of write (" + strings.Join(allActs, ", ") + ")"
			}
			if !slices.Contains(kept, a) {
				kept = append(kept, a)
			}
		}
		slices.Sort(kept)
		out[site] = kept
	}
	return out, ""
}

// grantAllowed says why raw isn't a URL g's browser may open, as
// browser.Allowed does for a grant's site list, or browser.AllowedFull for a
// full-scope one, whose named sites are its sites.
func grantAllowed(g *Grant, raw string) (code, why string) {
	var sites []string
	if g.Request.Browser != nil {
		sites = g.Request.Browser.Sites
	}
	if fullScoped(g) {
		return browser.AllowedFull(raw, sites)
	}
	if chromeGrant(g) {
		return browser.Allowed(raw, sites)
	}
	return hostedAllowed(raw, sites)
}

// hostedAllowed says why raw isn't a URL planque's own browser may open or stand on, as browser.Allowed does, and closes the
// sites it never opens (browser.HostedClosed), whoever listed them and whenever.
func hostedAllowed(raw string, sites []string) (code, why string) {
	if code, why = browser.Allowed(raw, sites); code != "" {
		return code, why
	}
	if why = browser.HostedClosed(browser.Site(raw)); why != "" {
		return browser.CodeSiteBlocked, why
	}
	return "", ""
}

// stepAct is the kind of write st is on page, or "" for a step that sends
// nothing: told from markup, as the extension's guard tells it. A fill into
// a password field, a sealed sign-in, or a submit on a page with a password
// field signs in; a file field uploads; a click on a control, Enter (pressed,
// or a line break typed key by key into a field that isn't a textarea:
// keyedLine), or a fill into a field holding the person's own details
// submits, as does any other fill, select, tick or key but Escape (an arrow
// on a script-driven list makes a select's choice): a page's script reads a
// field as it changes, so none of them can be shown to send nothing (on a
// page with a password field they sign in). A link's click goes where the
// page itself points (a link the page shows), and Escape, scrolls and back
// send nothing.
func stepAct(page browser.Page, st browser.Step) string {
	field := func(ref string) *browser.Field {
		for i := range page.Fields {
			if page.Fields[i].Ref == ref {
				return &page.Fields[i]
			}
		}
		return nil
	}
	hasPassword := slices.ContainsFunc(page.Fields, func(f browser.Field) bool { return f.Kind == "password" })
	submits := func() string {
		if hasPassword {
			return actSignIn
		}
		return actSubmit
	}
	switch {
	case len(st.Saved) > 0:
		return actSignIn
	case st.Fill != "":
		f := field(st.Fill)
		switch {
		case f == nil:
			return actSubmit
		case f.Kind == "password":
			return actSignIn
		case f.Kind == "file":
			return actUpload
		case keyedLine(page, st):
			return submits()
		case f.Personal:
			return actSubmit
		}
		// Any other fill is a write too: a page's own script reads a field
		// as it's typed into, with no submit, so "sends nothing" can't be
		// shown for typing, and what the taf types may be what it read
		// elsewhere. On a page with a password field it signs in.
		return submits()
	case st.Select != "", st.Tick != "":
		// The option picked or the box ticked is itself what the taf knows,
		// and the page reads it on change; a control can also save on change
		// with no submit (a share setting's "Anyone with the link").
		return submits()
	case st.Press != "":
		// Escape closes; every other key is a write. An arrow on a
		// script-driven list or group (role listbox, radiogroup) makes the
		// same choice a select does, and the page can save it on change.
		if st.Key == "Escape" {
			return ""
		}
		return submits()
	case st.Click != "":
		for _, l := range page.Links {
			if l.Ref == st.Click {
				return ""
			}
		}
		if f := field(st.Click); f != nil && f.Kind == "file" {
			return actUpload
		}
		return submits()
	}
	return ""
}

// keyedLine says st types a line break key by key into one of page's fields
// that isn't a textarea: an Enter there, as the page takes it (the worker's
// typedEnter and the extension's writeKind). In a textarea it's text.
func keyedLine(page browser.Page, st browser.Step) bool {
	if st.Fill == "" || !st.Keys || !strings.ContainsAny(st.Value, "\r\n") {
		return false
	}
	i := slices.IndexFunc(page.Fields, func(f browser.Field) bool { return f.Ref == st.Fill })
	return i >= 0 && page.Fields[i].Kind != "textarea"
}

// fullStepRefusal says why st can't run on page under g's full scope: a
// write-class act on a host the Card doesn't name for that kind of write.
// It answers the code, its words, and the host and kind the owner's phone
// offers to add (site_not_named). A grant that isn't full-scope, and a step
// that sends nothing, are never refused here.
func fullStepRefusal(g *Grant, page browser.Page, st browser.Step) (code, why, host, act string) {
	if !fullScoped(g) {
		return "", "", "", ""
	}
	act = stepAct(page, st)
	if act == "" {
		// A link sends nothing of its own, but on a page that can pay a link
		// can be the pay: a one-tap buy drawn as <a href="#"> with a script.
		if st.Click != "" && linkHoldsMoney(page, st.Click) {
			return browser.CodePaymentStep, "this page can take a payment, so a link on it is held as money: it may be the page's own pay, whatever its words say. Paying is browse_pay's, or the owner's own in a hand-over", "", ""
		}
		return "", "", "", ""
	}
	// The purchase hold: a click or Enter (pressed, or a line break typed
	// key by key into a one-line field) that submits or signs in, on a
	// page that can pay by its structure or shows a price with its
	// currency, is held as money on every site, named for submit or not.
	// Only browse_pay, or the owner's own hand-over, pays
	// (browser.HoldsMoney; no word is needed to hold it).
	if act != actUpload && (st.Click != "" || st.Press != "" && st.Key == "Enter" || keyedLine(page, st)) && browser.HoldsMoney(page) {
		return browser.CodePaymentStep, "this page can take a payment or shows a price, so a click or Enter on it is held as money, whatever the Card names for the site: paying is browse_pay's, or the owner's own in a hand-over", "", ""
	}
	return namedFor(g, page.URL, act)
}

// linkHoldsMoney says a click on the link ref is held as money under the
// full scope's purchase hold, by structure: on a page that can pay
// (browser.CanPay: a payment page, one that takes a payment, or one showing
// a saved card) every link is, since any of them may be the page's own pay;
// on a page that only shows a price, a link that stays on the page (only its
// fragment differs, or it isn't an http(s) address) is, since it goes
// nowhere but the page's script. A link to another page goes: that page is
// read before anything on it runs.
func linkHoldsMoney(page browser.Page, ref string) bool {
	i := slices.IndexFunc(page.Links, func(l browser.Link) bool { return l.Ref == ref })
	if i < 0 {
		return false
	}
	if browser.CanPay(page) {
		return true
	}
	return browser.PriceShown(page) && staysOnPage(page.Links[i].URL, page.URL)
}

// staysOnPage says the link target goes nowhere but the page it's on: an
// address that isn't http(s) (or isn't one at all), or the page's own
// address with only its fragment changed.
func staysOnPage(target, page string) bool {
	t, err := url.Parse(strings.TrimSpace(target))
	if err != nil || target == "" || (t.Scheme != "https" && t.Scheme != "http") {
		return true
	}
	p, err := url.Parse(page)
	if err != nil {
		return true
	}
	t.Fragment, t.RawFragment, p.Fragment, p.RawFragment = "", "", "", ""
	return t.String() == p.String()
}

// namedFor says why act can't run on raw's host under g's full scope, or ""
// when the Card names that host for that kind of write.
func namedFor(g *Grant, raw, act string) (code, why, host, kind string) {
	b := g.Request.Browser
	host = browser.Site(raw)
	for _, s := range b.Sites {
		if browser.Named(host, []string{s}) && slices.Contains(actsOf(b, s), act) {
			return "", "", "", ""
		}
	}
	what := map[string]string{actSignIn: "sign in", actSubmit: "submit or change something", actUpload: "upload a file"}[act]
	return browser.CodeSiteNotNamed, "this step would " + what + " on " + host + ", which this Card doesn't name for that: the owner's phone asks them, and nothing ran", host, act
}

// fullSitesSigned is a full grant's proof for its Chrome: the phone's v2
// signature over its scope and named sites, relayed as the phone made it.
func fullSitesSigned(g *Grant) chromeSitesSigned {
	return chromeSitesSigned{V: 2, Scope: chromeScopeFull, Sites: namedSites(g.Request.Browser), Sig: g.ChromeSitesSig}
}

// sitesSignedOf is g's proof of its sites for its Chrome: v2 for a
// full-scope grant, else v1 (the phone's signature over the list, or a
// pairing that carried it).
func sitesSignedOf(g *Grant, carried bool) chromeSitesSigned {
	if fullScoped(g) {
		return fullSitesSigned(g)
	}
	return chromeSitesSigned{Sites: g.Request.Browser.Sites, Sig: g.ChromeSitesSig, Carried: carried}
}

// chromeScopeRefusal says why scope can't be what the owner's approval of g
// signs, or "": "full" only for a grant in their Chrome while
// PLANQUE_CHROME_FULL offers it, and a grant with no site is approved only
// with it (a listed grant names its sites).
func (s *Server) chromeScopeRefusal(g *Grant, scope string) string {
	switch scope {
	case "":
		if chromeGrant(g) && len(g.Request.Browser.Sites) == 0 {
			return "this connection names no site, so it's approved only with chrome_scope full: nothing was granted"
		}
		return ""
	case chromeScopeFull:
		if !chromeGrant(g) {
			return "chrome_scope is only for a grant that uses the owner's own Chrome: nothing was granted"
		}
		if !s.ChromeFull {
			return "the owner's Chrome without a site list isn't offered now: nothing was granted"
		}
		return ""
	}
	return `chrome_scope is "full", or left out: nothing was granted`
}

// askedSites reads a site change's sites: each a site's name, or a named
// site with its kinds of write ({site, acts}). It answers the names, the
// acts asked per site, and why it can't be read.
func askedSites(in []json.RawMessage) ([]string, map[string][]string, string) {
	names := make([]string, 0, len(in))
	var acts map[string][]string
	for _, raw := range in {
		var name string
		if json.Unmarshal(raw, &name) == nil {
			names = append(names, name)
			continue
		}
		var n namedSite
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&n); err != nil {
			return nil, nil, "sites: each is a site, or {site, acts}"
		}
		site := strings.ToLower(strings.TrimSpace(n.Site))
		if acts == nil {
			acts = map[string][]string{}
		}
		if _, twice := acts[site]; twice {
			return nil, nil, "sites: " + site + " is named twice"
		}
		// {site} alone says nothing of its kinds: [] reads only, and a bare site is named for every kind.
		if n.Acts == nil {
			return nil, nil, "sites: " + site + " carries no acts: give [] to name it for reading only, or the site alone for every kind"
		}
		acts[site] = n.Acts
		names = append(names, site)
	}
	return names, acts, ""
}

// actsEqual says a and b name the same kinds of write for every site.
func actsEqual(a, b *BrowserRequest) bool {
	return slices.EqualFunc(namedSites(a), namedSites(b), func(x, y namedSite) bool {
		return x.Site == y.Site && slices.Equal(x.Acts, y.Acts)
	})
}

// chromeURLReadFull is chromeURLRead for a full-scope grant: any address on
// a site the Card names, any site's start page (its host, nothing after the
// slash), or the latest read's page, the address it was opened as, or one
// of its links, as they were read. A URL the model put together, with a
// path or a query of its own, on a site the Card doesn't name, is held: a
// page could lead the taf to carry what it read off in an address. The
// words name the host and the path's first characters, never the whole
// address.
func chromeURLReadFull(g *Grant, raw string, latest *chromeRead) (string, string) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return CodeURLNotRead, "the address isn't one the taf may open: https, with a host"
	}
	host := strings.ToLower(u.Hostname())
	if browser.Named(host, g.Request.Browser.Sites) {
		return "", ""
	}
	if u.Port() == "" && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" {
		return "", ""
	}
	if latest != nil && (raw == latest.URL || latest.Asked != "" && raw == latest.Asked || slices.Contains(latest.Links, raw)) {
		return "", ""
	}
	start := u.EscapedPath()
	if r := []rune(start); len(r) > 12 {
		start = string(r[:12]) + "…"
	}
	return CodeURLNotRead, "the taf made a link to " + host + start + " on a site this Card doesn't name, so it didn't open it: open that site's start page, or a link a page showed, exactly as given"
}
