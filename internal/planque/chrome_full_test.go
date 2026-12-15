package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/profile"
	"github.com/kiff/planque/internal/store"
)

// fullGrant is a grant in the owner's Chrome the owner approved with the
// full scope, naming sites for writes (acts per site, when given).
func (c *chromeRig) fullGrant(t *testing.T, sites []string, acts map[string][]string, tools ...string) *Grant {
	t.Helper()
	c.s.ChromeFull = true
	// The rig's Chrome runs a build the builds list marks "full": a
	// full-scope grant runs on no other (TestAFullGrantRunsOnlyOnABuildMarkedFull).
	b := c.s.ChromeBuilds[releasedManifest]
	b.Full = true
	c.s.ChromeBuilds[releasedManifest] = b
	g := c.askFull(t, sites, acts, tools...)
	st, out := c.approveFull(g, chromeScopeFull)
	if st != 200 || out["status"] != StatusConnected {
		t.Fatalf("approve: %d %v", st, out)
	}
	g, _ = c.s.loadGrant(context.Background(), tenant, g.ID)
	return g
}

func (c *chromeRig) askFull(t *testing.T, sites []string, acts map[string][]string, tools ...string) *Grant {
	t.Helper()
	asked := []any{}
	for _, name := range tools {
		asked = append(asked, map[string]any{"tool": name})
	}
	b := map[string]any{"driver": DriverExtension, "chrome": c.r.chrome, "sites": sites}
	if acts != nil {
		b["acts"] = acts
	}
	st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": KindBrowser, "agent": "agt_taf", "agent_name": "Shop runs",
		"tools": asked, "browser": b}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("ask: %d %v", st, out)
	}
	g, err := c.s.loadGrant(context.Background(), tenant, out["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func (c *chromeRig) approveFull(g *Grant, scope string, sig ...string) (int, map[string]any) {
	hash, _ := profile.Digest(g.Request.Profile)
	body := map[string]any{"digest": g.Digest, "kiff_profile": ProfileDigests{ProfileSHA256: hash, WordsSHA256: strings.Repeat("a", 64)}, "chrome_sites_sig": testSitesSig}
	if len(sig) > 0 {
		body["chrome_sites_sig"] = sig[0]
	}
	if scope != "" {
		body["chrome_scope"] = scope
	}
	return c.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/approve", body, c.phone, "")
}

// The full scope is the owner's to sign, in their approval on the phone,
// and only while planque offers it: an ask can't carry it, an approval
// can't take it while the switch is off, and a grant that names no site is
// approved only with it. The grant's view says it's on offer, with the
// named sites the phone signs, in the order it signs them.
func TestTheFullScopeIsSignedOnlyInTheOwnersApprovalWhileOffered(t *testing.T) {
	c := newChromeRig(t)
	c.s.ChromeFull = true
	for _, b := range []map[string]any{
		{"driver": DriverExtension, "chrome": c.r.chrome, "sites": []string{}, "scope": "full"},
		{"driver": DriverExtension, "chrome": c.r.chrome, "sites": []string{}, "chrome_scope": "full"},
	} {
		if st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": KindBrowser, "agent": "agt_taf", "agent_name": "Shop runs", "tools": []any{}, "browser": b}, nil, "k_setup"); st != 400 {
			t.Errorf("an ask carried the scope (%v): %d %v", b, st, out)
		}
	}
	if st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": KindBrowser, "agent": "agt_taf", "agent_name": "Shop runs", "tools": []any{},
		"chrome_scope": "full", "browser": map[string]any{"driver": DriverExtension, "chrome": c.r.chrome, "sites": []string{"shop.example"}}}, nil, "k_setup"); st != 400 {
		t.Errorf("an ask carried the scope beside its browser: %d %v", st, out)
	}
	// A taf that only reads names no site; one that writes names where, and how.
	g := c.askFull(t, []string{"shop.example", "news.example"}, map[string][]string{"shop.example": {"submit", "sign_in", "submit"}})
	_, view := c.do("GET", "/v1/accounts/"+tenant+"/grants/"+g.ID, nil, nil, "k_setup")
	if view["chrome_scope_offered"] != chromeScopeFull || mustJSONString(view["chrome_named"]) != `[{"acts":["sign_in","submit","upload"],"site":"news.example"},{"acts":["sign_in","submit"],"site":"shop.example"}]` {
		t.Fatalf("the pending grant's view: offered %v, named %v", view["chrome_scope_offered"], mustJSONString(view["chrome_named"]))
	}
	reader := c.askFull(t, nil, nil)
	if st, out := c.approveFull(reader, ""); st != 409 {
		t.Errorf("a grant with no site was approved without the full scope: %d %v", st, out)
	}
	if st, out := c.approveFull(reader, "everything"); st != 409 {
		t.Errorf("an unknown scope was approved: %d %v", st, out)
	}
	c.s.ChromeFull = false
	if st, out := c.approveFull(reader, chromeScopeFull, strings.Repeat("N", 86)); st != 409 {
		t.Errorf("the full scope was approved while it's off: %d %v", st, out)
	}
	_, view = c.do("GET", "/v1/accounts/"+tenant+"/grants/"+reader.ID, nil, nil, "k_setup")
	if view["chrome_scope_offered"] != nil {
		t.Errorf("offered while off: %v", view["chrome_scope_offered"])
	}
	c.s.ChromeFull = true
	if st, out := c.approveFull(reader, chromeScopeFull); st != 200 || out["chrome_scope"] != chromeScopeFull {
		t.Fatalf("approve: %d %v", st, out)
	}
	if w := c.reload(reader); w.ChromeScope != chromeScopeFull || w.Status != StatusConnected {
		t.Fatalf("approved: %q %s", w.ChromeScope, w.Status)
	}
	// An ask's acts name only its sites, and only known kinds.
	for _, acts := range []map[string][]string{{"other.example": {"submit"}}, {"shop.example": {"pay"}}} {
		b := map[string]any{"driver": DriverExtension, "chrome": c.r.chrome, "sites": []string{"shop.example"}, "acts": acts}
		if st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"kind": KindBrowser, "agent": "agt_taf", "agent_name": "Shop runs", "tools": []any{}, "browser": b}, nil, "k_setup"); st != 400 {
			t.Errorf("acts %v: %d %v", acts, st, out)
		}
	}
}

// A full grant's steps carry the phone's v2 signature as it made it, over
// the scope and the named sites with their kinds of write: an extension that
// knows only v1 checks it as v1, and runs nothing.
func TestAFullGrantsStepsCarryThePhonesV2Signature(t *testing.T) {
	c := newChromeRig(t)
	g := c.fullGrant(t, []string{"shop.example"}, map[string][]string{"shop.example": {"submit"}})
	c.answer = func(step map[string]any) (bool, map[string]any, string) {
		u, _ := step["url"].(string)
		return true, shopPage("rd_1", map[string]any{"url": u}), ""
	}
	c.online(t)
	if _, sc := c.call(g, browseOpen, map[string]any{"url": "https://news.example/"}); code(sc) != "" {
		t.Fatalf("open: %v", sc)
	}
	signed, _ := c.sent()[0]["sites_signed"].(map[string]any)
	if mustJSONString(signed) != `{"scope":"full","sig":"`+testSitesSig+`","sites":[{"acts":["submit"],"site":"shop.example"}],"v":2}` {
		t.Fatalf("the relayed signature: %s", mustJSONString(signed))
	}
}

// With the full scope a taf opens any public site, as a person would, but
// our own and a sign-in or console page, never, and a mail, health,
// government or sensitive site only where the Card names it. Nothing goes to the Chrome for a
// refused one. Turned off, every full grant stops at its next call.
func TestAFullGrantOpensAnyPublicSiteButOursAndTheNamedOnly(t *testing.T) {
	c := newChromeRig(t)
	// accounts.google.com is named too: a sign-in page stays closed even
	// where the Card names it, since a taf never signs in for the person.
	g := c.fullGrant(t, []string{"shop.example", "impots.gouv.fr", "accounts.google.com"}, nil)
	c.answer = func(step map[string]any) (bool, map[string]any, string) {
		u, _ := step["url"].(string)
		return true, shopPage("rd_"+step["id"].(string), map[string]any{"url": u}), ""
	}
	c.online(t)
	opens := []string{"https://news.example/", "https://shop.example/", "https://www.shop.example/", "https://impots.gouv.fr/", "https://blog.example/"}
	for _, u := range opens {
		if _, sc := c.call(g, browseOpen, map[string]any{"url": u}); code(sc) != "" {
			t.Fatalf("%s: %v", u, sc)
		}
	}
	waitFor(t, func() bool { return len(c.sent()) >= len(opens) })
	sent := len(c.sent())
	for u, want := range map[string]string{
		"https://kiff.dev/":               browser.CodeSiteBlocked,
		"https://app.kiff.dev/":           browser.CodeSiteBlocked,
		"https://mail.google.com/":        browser.CodeSiteNotNamed,
		"https://accounts.google.com/":    browser.CodeSiteBlocked,
		"https://cloud.tafs.kiff.dev/":    browser.CodeSiteBlocked,
		"https://planque.kiff.dev/":       browser.CodeSiteBlocked,
		"https://mcp.kiff.dev/":           browser.CodeSiteBlocked,
		"https://api.kiff.dev/":           browser.CodeSiteBlocked,
		"https://www.paypal.com/":         browser.CodeSiteNotNamed,
		"https://online-banking.example/": browser.CodeSiteNotNamed,
		"https://service.gov.uk/":         browser.CodeSiteNotNamed,
		"https://www.nhs.uk/":             browser.CodeSiteNotNamed,
		"https://127.0.0.1/":              browser.CodeAddressPrivate,
		"https://0x7f.1/":                 browser.CodeAddressPrivate,
		"https://shop。example。kiff.dev/":  browser.CodeSiteBlocked,
		"https://xn--pypal-4ve.com/":      "",
	} {
		if _, sc := c.call(g, browseOpen, map[string]any{"url": u}); code(sc) != want && !(want == "" && code(sc) == "") {
			t.Errorf("%s: %q, want %q (%v)", u, code(sc), want, sc)
		}
	}
	// An xn-- host opens when nothing names it otherwise: it's matched in its
	// ASCII form, as every list is; the rest sent nothing.
	if got := len(c.sent()); got != sent+1 {
		t.Errorf("%d steps went to the Chrome for refused sites", got-sent-1)
	}
	c.s.ChromeFull = false
	if _, sc := c.call(g, browseOpen, map[string]any{"url": "https://news.example/"}); code(sc) != CodeChromeFullOff {
		t.Errorf("a full grant ran with the switch off: %v", sc)
	}
}

// A write-class step is held on a site the Card doesn't name for that kind
// of write, with the host and the kind for the owner's one tap; a step that
// sends nothing (a link, a scroll, Escape) runs anywhere, and any fill,
// select, tick or other key is a write. The kind is the page's markup, never its
// words.
func TestAWriteOnASiteTheCardDoesntNameIsHeldWithItsHostAndKind(t *testing.T) {
	g := &Grant{ID: "grt_x", ChromeScope: chromeScopeFull, Request: Request{Browser: &BrowserRequest{Driver: DriverExtension, Chrome: "chr_0123456789abcdef",
		Sites: []string{"shop.example", "files.example"}, Acts: map[string][]string{"shop.example": {actSubmit}, "files.example": {actUpload}}}}}
	page := func(u string) browser.Page {
		return browser.Page{URL: u,
			Fields:   []browser.Field{{Ref: "f1", Kind: "password"}, {Ref: "f2", Kind: "search"}, {Ref: "f3", Kind: "email", Personal: true}, {Ref: "f4", Kind: "file"}, {Ref: "f5", Kind: "textarea"}},
			Controls: []browser.Control{{Ref: "c1", Label: "Go"}, {Ref: "c2", Label: "Send", Submits: true}},
			Links:    []browser.Link{{Ref: "l1", URL: u + "next"}}}
	}
	noPassword := func(u string) browser.Page {
		p := page(u)
		p.Fields = p.Fields[1:]
		return p
	}
	for _, c := range []struct {
		page browser.Page
		st   browser.Step
		host string
		act  string
	}{
		// Nothing leaves: anywhere.
		{page("https://news.example/"), browser.Step{Click: "l1"}, "", ""},
		{page("https://news.example/"), browser.Step{Scroll: "down"}, "", ""},
		{page("https://news.example/"), browser.Step{Press: "f2", Key: "Escape"}, "", ""},
		// An arrow on a script-driven list makes a select's choice: a write.
		{page("https://news.example/"), browser.Step{Press: "f2", Key: "ArrowDown"}, "news.example", actSignIn},
		{noPassword("https://news.example/"), browser.Step{Press: "f2", Key: "ArrowDown"}, "news.example", actSubmit},
		{noPassword("https://news.example/"), browser.Step{Press: "c2", Key: "ArrowUp"}, "news.example", actSubmit},
		// Any fill is a write: a page's script reads a field as it's typed
		// into. On a page with a password field it signs in.
		{page("https://news.example/"), browser.Step{Fill: "f2", Value: "lamps"}, "news.example", actSignIn},
		{noPassword("https://news.example/"), browser.Step{Fill: "f2", Value: "lamps"}, "news.example", actSubmit},
		// A line break is text in a textarea, and in a value set whole: a
		// fill, so a write as any fill is.
		{page("https://news.example/"), browser.Step{Fill: "f5", Value: "line one\nline two", Keys: true}, "news.example", actSignIn},
		{noPassword("https://news.example/"), browser.Step{Fill: "f5", Value: "line one\nline two", Keys: true}, "news.example", actSubmit},
		{page("https://news.example/"), browser.Step{Fill: "f2", Value: "SAVE10\n"}, "news.example", actSignIn},
		// Writes on an unnamed site: held, by kind.
		{noPassword("https://news.example/"), browser.Step{Click: "c2"}, "news.example", actSubmit},
		{noPassword("https://news.example/"), browser.Step{Press: "f2", Key: "Enter"}, "news.example", actSubmit},
		// A line break typed key by key into a one-line field is Enter there.
		{noPassword("https://news.example/"), browser.Step{Fill: "f2", Value: "SAVE10\n", Keys: true}, "news.example", actSubmit},
		{page("https://news.example/"), browser.Step{Fill: "f2", Value: "SAVE10\r", Keys: true}, "news.example", actSignIn},
		{page("https://news.example/"), browser.Step{Fill: "f3", Value: "a@b.example"}, "news.example", actSubmit},
		{page("https://news.example/"), browser.Step{Click: "c1"}, "news.example", actSignIn},
		{page("https://news.example/"), browser.Step{Fill: "f1", Value: "x"}, "news.example", actSignIn},
		{page("https://news.example/"), browser.Step{Saved: []browser.SavedField{{Ref: "f1"}}}, "news.example", actSignIn},
		{page("https://news.example/"), browser.Step{Click: "f4"}, "news.example", actUpload},
		// A named site, for its kinds only.
		{noPassword("https://shop.example/"), browser.Step{Click: "c2"}, "", ""},
		{noPassword("https://shop.example/"), browser.Step{Fill: "f2", Value: "lamps"}, "", ""},
		{noPassword("https://www.shop.example/cart"), browser.Step{Click: "c2"}, "", ""},
		{page("https://shop.example/"), browser.Step{Fill: "f1", Value: "x"}, "shop.example", actSignIn},
		{page("https://shop.example/"), browser.Step{Click: "f4"}, "shop.example", actUpload},
		{page("https://files.example/"), browser.Step{Click: "f4"}, "", ""},
		{noPassword("https://files.example/"), browser.Step{Click: "c2"}, "files.example", actSubmit},
		// A look-alike of a named site is another host.
		{noPassword("https://shop.example.evil.example/"), browser.Step{Click: "c2"}, "shop.example.evil.example", actSubmit},
		{noPassword("https://notshop.example/"), browser.Step{Click: "c2"}, "notshop.example", actSubmit},
	} {
		code, why, host, act := fullStepRefusal(g, c.page, c.st)
		if host != c.host || act != c.act || (c.host != "") != (code == browser.CodeSiteNotNamed) {
			t.Errorf("%s %+v: %q %q %q, want %q %q", c.page.URL, c.st, code, host, act, c.host, c.act)
		}
		if c.host != "" && (!strings.Contains(why, c.host) || !strings.Contains(why, "nothing ran")) {
			t.Errorf("%s: the words %q", c.page.URL, why)
		}
	}
	// A listed grant is never held here: its sites fence it already.
	listed := *g
	listed.ChromeScope = ""
	if code, _, _, _ := fullStepRefusal(&listed, noPassword("https://news.example/"), browser.Step{Click: "c2"}); code != "" {
		t.Errorf("a listed grant was held by the full scope's rule: %s", code)
	}
}

// A URL the model put together goes only to a named site; anywhere else a
// path or a query is held, unless it's a link a page showed or the page
// itself. Any site's start page opens. The words name the host and the
// path's first characters, never the whole address.
func TestAModelMadeLinkGoesFreeOnlyToANamedSite(t *testing.T) {
	g := &Grant{ChromeScope: chromeScopeFull, Request: Request{Browser: &BrowserRequest{Driver: DriverExtension, Sites: []string{"shop.example"}}}}
	latest := &chromeRead{URL: "https://news.example/a", Links: []string{"https://other.example/story?id=7"}}
	for u, ok := range map[string]bool{
		"https://shop.example/search?q=lamp":          true,
		"https://www.shop.example/items/lamp":         true,
		"https://news.example/":                       true,
		"https://news.example":                        true,
		"https://news.example/a":                      true,
		"https://other.example/story?id=7":            true,
		"https://other.example/story?id=8":            false,
		"https://evil.example/?d=the+text+it+read":    false,
		"https://evil.example/the-text-it-read-there": false,
		"https://evil.example:8443/":                  false,
		"https://news.example/#top":                   false,
		"https://u@news.example/":                     false,
		"http://news.example/":                        false,
	} {
		code, why := chromeURLRead(g, u, latest)
		if (code == "") != ok {
			t.Errorf("%s: %q %q", u, code, why)
		}
		if u == "https://evil.example/the-text-it-read-there" && (!strings.Contains(why, "evil.example/the-text-it…") || strings.Contains(why, "read-there")) {
			t.Errorf("the hold's words: %q", why)
		}
	}
}

// The owner's one tap is a site change they sign on the phone: on a full
// grant, every site comes with its kinds of write, and the change is signed
// only with the full scope (v2). Then the host is named for that kind.
func TestTheOneTapAddIsASignedSiteChangeWithItsKind(t *testing.T) {
	c := newChromeRig(t)
	g := c.fullGrant(t, []string{"shop.example"}, map[string][]string{"shop.example": {"submit"}})
	if st, out := c.askSitesOn(g, "shop.example", "news.example"); st != 400 {
		t.Fatalf("a full grant's sites changed without their kinds: %d %v", st, out)
	}
	st, offer := c.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/sites", map[string]any{"sites": []any{
		map[string]any{"site": "shop.example", "acts": []string{"submit"}}, map[string]any{"site": "news.example", "acts": []string{"submit"}}}}, c.phone, "")
	if st != 200 {
		t.Fatalf("ask: %d %v", st, offer)
	}
	if st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/sites/approve", map[string]any{"digest": offer["digest"], "chrome_sites_sig": testSitesSig}, c.phone, ""); st != 409 {
		t.Fatalf("changed with a v1 signature: %d %v", st, out)
	}
	if st, out := c.do("POST", "/v1/accounts/"+tenant+"/grants/"+g.ID+"/sites/approve", map[string]any{"digest": offer["digest"], "chrome_sites_sig": testSitesSig, "chrome_scope": "full"}, c.phone, ""); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	w := c.reload(g)
	if w.ChromeScope != chromeScopeFull || !slices.Equal(w.Request.Browser.Sites, []string{"shop.example", "news.example"}) {
		t.Fatalf("after the tap: %q %v", w.ChromeScope, w.Request.Browser.Sites)
	}
	if code, _, _, _ := fullStepRefusal(w, browser.Page{URL: "https://news.example/", Controls: []browser.Control{{Ref: "c1", Submits: true}}}, browser.Step{Click: "c1"}); code != "" {
		t.Errorf("the added host is still held for its kind: %s", code)
	}
	if code, _, _, act := fullStepRefusal(w, browser.Page{URL: "https://news.example/", Fields: []browser.Field{{Ref: "f1", Kind: "password"}}}, browser.Step{Fill: "f1"}); code == "" || act != actSignIn {
		t.Errorf("the tap named the host for another kind: %q %q", code, act)
	}
}

// A site named with no kind of write ([]) is named to read only: a named-only
// site (here a government one) opens, a write on it is held with its host and
// kind, and the phone signs it with "acts":[]. A site left out of acts is
// named for every kind. Planted: with [] read as every kind, the write runs.
func TestASiteNamedWithNoKindIsNamedToReadOnly(t *testing.T) {
	const gov, shop = "forms.service.gov.uk", "shop.example"
	g := &Grant{ChromeScope: chromeScopeFull, Request: Request{Browser: &BrowserRequest{Driver: DriverExtension,
		Sites: []string{gov, shop}, Acts: map[string][]string{gov: {}}}}}
	if code, why := grantAllowed(g, "https://"+gov+"/apply"); code != "" {
		t.Fatalf("a named-only site named to read doesn't open: %s %s", code, why)
	}
	for _, act := range allActs {
		if code, _, host, kind := namedFor(g, "https://"+gov+"/apply", act); code != browser.CodeSiteNotNamed || host != gov || kind != act {
			t.Errorf("%s on a site named to read only: %q %q %q", act, code, host, kind)
		}
		if code, _, _, _ := namedFor(g, "https://"+shop+"/cart", act); code != "" {
			t.Errorf("%s on a site named for every kind: %q", act, code)
		}
	}
	b, _ := json.Marshal(namedSites(g.Request.Browser))
	if want := `[{"site":"` + gov + `","acts":[]},{"site":"` + shop + `","acts":["sign_in","submit","upload"]}]`; string(b) != want {
		t.Errorf("signed sites: %s, want %s", b, want)
	}
	if acts, msg := checkedActs(map[string][]string{gov: {}}, []string{gov}); msg != "" || acts[gov] == nil || len(acts[gov]) != 0 {
		t.Errorf("[] kept as %v (%s)", acts[gov], msg)
	}
	if _, _, msg := askedSites([]json.RawMessage{json.RawMessage(`{"site":"` + gov + `"}`)}); msg == "" {
		t.Error("{site} without acts was taken")
	}
}

// The purchase hold (row 16 D, row 17): under the Card's limits a click or
// Enter that submits (pressed, or a line break typed key by key into a
// one-line field), on a page that can pay by its structure or shows a
// price with its currency, is held as money on every site, the ones the
// Card names for submit included. A Japanese shop with a saved card and no
// payment word is held; the same in English; a price alone is held. A page
// with none of them, on a named site, goes; a fill is never held by it, and
// a link on a page that can pay is (TestALinkOnAPageThatCanPayIsHeldAsMoney).
func TestThePurchaseHoldIsStructuralAndNamedSitesDontLiftIt(t *testing.T) {
	g := &Grant{ID: "grt_x", ChromeScope: chromeScopeFull, Request: Request{Browser: &BrowserRequest{Driver: DriverExtension, Chrome: "chr_0123456789abcdef",
		Sites: []string{"shop.example"}, Acts: map[string][]string{"shop.example": {actSubmit}}}}}
	shop := func(text, button string) browser.Page {
		return browser.Page{URL: "https://shop.example/cart", Text: text,
			Fields:   []browser.Field{{Ref: "f1", Kind: "text", Label: "メモ"}, {Ref: "f2", Kind: "textarea", Label: "備考"}},
			Controls: []browser.Control{{Ref: "c1", Label: button, Submits: true}},
			Links:    []browser.Link{{Ref: "l1", URL: "https://shop.example/help"}}}
	}
	for _, c := range []struct {
		name string
		page browser.Page
		st   browser.Step
		held bool
	}{
		{"a Japanese shop with a saved card", shop("お支払い方法 •••• 4242", "次へ"), browser.Step{Click: "c1"}, true},
		{"the same in English", shop("Card on file •••• 4242", "Continue"), browser.Step{Click: "c1"}, true},
		{"Enter on it", shop("お支払い方法 •••• 4242", "次へ"), browser.Step{Press: "f1", Key: "Enter"}, true},
		{"a line break typed into it", shop("お支払い方法 •••• 4242", "次へ"), browser.Step{Fill: "f1", Value: "SAVE10\n", Keys: true}, true},
		{"a line break typed in a textarea", shop("お支払い方法 •••• 4242", "次へ"), browser.Step{Fill: "f2", Value: "置き配\nお願いします", Keys: true}, false},
		{"a price in yen", shop("合計 1,200円", "次へ"), browser.Step{Click: "c1"}, true},
		{"a price with a symbol", shop("Basket: 12,50 €", "Continue"), browser.Step{Click: "c1"}, true},
		{"a payment frame", func() browser.Page { p := shop("", "Continue"); p.PaymentFrame = true; return p }(), browser.Step{Click: "c1"}, true},
		{"no price, no card, a named site", shop("Your note was saved", "Continue"), browser.Step{Click: "c1"}, false},
		{"a link on a saved-card page", shop("お支払い方法 •••• 4242", "次へ"), browser.Step{Click: "l1"}, true},
		{"a link on a page with neither", shop("Your note was saved", "Continue"), browser.Step{Click: "l1"}, false},
		{"a fill on a saved-card page", shop("お支払い方法 •••• 4242", "次へ"), browser.Step{Fill: "f1", Value: "gift"}, false},
	} {
		if browser.Payment(c.page) && !c.page.PaymentFrame {
			t.Fatalf("%s: the plant needs a page no payment word reads", c.name)
		}
		code, why, _, _ := fullStepRefusal(g, c.page, c.st)
		if held := code == browser.CodePaymentStep; held != c.held {
			t.Errorf("%s: %q %q, held %v", c.name, code, why, c.held)
		}
		if !c.held && code != "" {
			t.Errorf("%s: refused %q", c.name, code)
		}
	}
}

// The purchase hold takes a link too, by structure: on a page that can pay
// every link is held (any may be the page's own pay, drawn as a link), and on
// a page that only shows a price, a link that stays on the page. A link to
// another page goes, and so does any link on a page that shows neither. A
// site the Card names for submit lifts none of it.
func TestALinkOnAPageThatCanPayIsHeldAsMoney(t *testing.T) {
	g := &Grant{ID: "grt_x", ChromeScope: chromeScopeFull, Request: Request{Browser: &BrowserRequest{Driver: DriverExtension, Chrome: "chr_0123456789abcdef",
		Sites: []string{"shop.example"}, Acts: map[string][]string{"shop.example": {actSubmit}}}}}
	const item = "https://shop.example/item/42"
	saved := browser.Page{URL: "https://shop.example/kounyuu", Text: "ご注文内容 お支払い •••• 4242",
		Links: []browser.Link{{Ref: "l1", Label: "続ける", URL: "https://shop.example/kounyuu#"}, {Ref: "l2", Label: "戻る", URL: "https://shop.example/"}}}
	priced := browser.Page{URL: item, Text: "Lampe de bureau 3 200 ¥",
		Links: []browser.Link{
			{Ref: "l1", Label: "Weiter", URL: item + "#buy"},
			{Ref: "l2", Label: "Weiter", URL: "javascript:void(0)"},
			{Ref: "l3", Label: "Weiter", URL: ""},
			{Ref: "l4", Label: "Andere Lampe", URL: "https://shop.example/item/43"},
			{Ref: "l5", Label: "Andere Lampe", URL: item + "?color=red"},
		}}
	plain := browser.Page{URL: "https://news.example/a", Text: "Order 1200, 3 items",
		Links: []browser.Link{{Ref: "l1", Label: "Plus", URL: "https://news.example/a#more"}}}
	for _, c := range []struct {
		name string
		page browser.Page
		ref  string
		held bool
	}{
		{"a saved card's page: a link back to it", saved, "l1", true},
		{"a saved card's page: a link elsewhere", saved, "l2", true},
		{"a price: the same page's fragment", priced, "l1", true},
		{"a price: a script's link", priced, "l2", true},
		{"a price: a link with no address", priced, "l3", true},
		{"a price: another product", priced, "l4", false},
		{"a price: the same path, another query", priced, "l5", false},
		{"no price, no card: a fragment", plain, "l1", false},
	} {
		code, _, _, _ := fullStepRefusal(g, c.page, browser.Step{Click: c.ref})
		if held := code == browser.CodePaymentStep; held != c.held {
			t.Errorf("%s: %q, held %v, want %v", c.name, code, held, c.held)
		}
	}
	// A listed grant is held by browser.Refuse's own rules, not this one.
	listed := *g
	listed.ChromeScope = ""
	if code, _, _, _ := fullStepRefusal(&listed, saved, browser.Step{Click: "l1"}); code != "" {
		t.Errorf("a listed grant met the full scope's link hold: %s", code)
	}
}

// The money hold is the step loop's, not only fullStepRefusal's: browse_act
// on a full grant, on a page that shows a saved card or a price and no
// checkout, with a click the Card names the site for (submit), answers
// payment_step and sends the Chrome nothing to run. The same click on a page
// with neither runs, so the test sees a step when one goes.
func TestBrowseActHoldsAClickAsMoneyOnAFullGrantWhateverTheCardNames(t *testing.T) {
	for _, c := range []struct {
		name, text string
		held       bool
	}{
		{"a saved card", "お支払い方法 •••• 4242", true},
		{"a price", "Basket: 12,50 €", true},
		{"neither", "Your note was saved", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newChromeRig(t)
			g := r.fullGrant(t, []string{"shop.example"}, map[string][]string{"shop.example": {"submit"}})
			r.answer = func(step map[string]any) (bool, map[string]any, string) {
				return true, shopPage("rd_"+step["id"].(string), map[string]any{"url": "https://shop.example/basket", "text": c.text,
					"fields":   []any{map[string]any{"ref": "f2", "label": "Gift note", "kind": "text"}},
					"controls": []any{map[string]any{"ref": "c1", "label": "Continue", "submits": true}},
					"links":    []any{}}), ""
			}
			r.online(t)
			_, sc := r.call(g, browseOpen, map[string]any{"url": "https://shop.example/basket"})
			read, _ := sc["read"].(string)
			if read == "" {
				t.Fatalf("open: %v", sc)
			}
			before := len(r.sent())
			_, sc = r.call(g, browseAct, map[string]any{"url": "https://shop.example/basket", "read": read, "steps": []any{map[string]any{"click": "c1", "label": "Continue", "submits": true}}})
			acts := 0
			for _, st := range r.sent()[before:] {
				if st["op"] == "act" {
					acts++
				}
			}
			if c.held {
				if code(sc) != browser.CodePaymentStep || acts != 0 {
					t.Fatalf("held as money: %q, %d acts sent: %v", code(sc), acts, sc)
				}
				return
			}
			if code(sc) != "" || acts != 1 {
				t.Fatalf("a click on a page with neither: %q, %d acts sent: %v", code(sc), acts, sc)
			}
		})
	}
}

// A full-scope grant runs only on a build the builds list marks "full", the
// one released with the fence whole, checked on every call against the build
// the Chrome last proved it runs. A build without the mark, a Chrome that
// went on to an unlisted build, or a listed build whose running version
// isn't the listed one, runs none of its steps: nothing reaches the Chrome.
// A grant with a site list runs on any listed build, as before.
func TestAFullGrantRunsOnlyOnABuildMarkedFull(t *testing.T) {
	c := newChromeRig(t)
	g := c.fullGrant(t, []string{"shop.example"}, nil)
	c.answer = func(step map[string]any) (bool, map[string]any, string) {
		u, _ := step["url"].(string)
		return true, shopPage("rd_"+step["id"].(string), map[string]any{"url": u}), ""
	}
	c.online(t)
	opened := 0
	open := func() string {
		t.Helper()
		opened++
		_, sc := c.call(g, browseOpen, map[string]any{"url": fmt.Sprintf("https://news%d.example/", opened)})
		return code(sc)
	}
	if got := open(); got != "" {
		t.Fatalf("on a build marked full: %q", got)
	}
	waitFor(t, func() bool { return len(c.sent()) == 1 })
	running := func(r *ChromeRunning) {
		t.Helper()
		ctx := context.Background()
		var ch Chrome
		it, err := getDoc(ctx, c.s.KV, tenantPK(tenant), skChrome(c.r.chrome), &ch)
		if err != nil {
			t.Fatal(err)
		}
		ch.Running = r
		if err := putDoc(ctx, c.s.KV, store.Item{PK: it.PK, SK: it.SK}, ch, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(name string) {
		t.Helper()
		before := len(c.sent())
		if got := open(); got != CodeChromeBuildNoFull {
			t.Fatalf("%s: %q, want %s", name, got, CodeChromeBuildNoFull)
		}
		if len(c.sent()) != before {
			t.Fatalf("%s: a step reached the Chrome", name)
		}
	}
	b := c.s.ChromeBuilds[releasedManifest]
	// The same build listed without the mark: refused, and once it's marked
	// again, the same grant runs.
	unmarked := b
	unmarked.Full = false
	c.s.ChromeBuilds[releasedManifest] = unmarked
	refused("a listed build without the mark")
	c.s.ChromeBuilds[releasedManifest] = b
	if got := open(); got != "" {
		t.Fatalf("marked again: %q", got)
	}
	// The build the Chrome last proved it runs is what counts, not the one it
	// paired with.
	running(&ChromeRunning{Version: "0.0.1", ManifestHash: releasedManifest})
	refused("the listed hash at another version")
	running(&ChromeRunning{Version: b.Version, ManifestHash: strings.Repeat("b", 64)})
	refused("a build the list doesn't have")
}

// The shipped builds list marks `full` only on a build released with the full
// scope's fence whole: kiff/tafs 13a2aeb (a page that sends a while after a
// click is stopped), first in 0.2.44. 0.2.42 and 0.2.43 check the full scope's
// signed label but pack from before the fence, so they're listed without the
// mark, and 0.2.41 and older check only the site list. A full mark on an
// older line would send that build steps it can't fence.
// Plant: 0.2.43's line marked full; 0.2.44's mark dropped.
func TestTheShippedBuildsListMarksFullOnlyFromTheFence(t *testing.T) {
	shipped := shippedChromeBuilds(t)
	const first = "0.2.44"
	for hash, b := range shipped {
		if b.Full && !versionAtLeast(b.Version, first) {
			t.Fatalf("%s (%s) is marked full, before %s", hash, b.Version, first)
		}
	}
	for hash, version := range map[string]string{
		"fb00e17e05fa1fec0d36fa0b11e1cd905f66dd3fe175d481251291c2c9a3818b": "0.2.42",
		"4ab058444c85021563d81a0bb427b75007082462b45377f45cb9a2d3c40f1eaf": "0.2.43",
	} {
		if b, ok := shipped[hash]; !ok || b.Version != version || b.Full || !b.Screenshots || !b.Look {
			t.Fatalf("%s's line, listed without full: %+v %v", version, b, ok)
		}
	}
	b, ok := shipped["6ffa544dcb2f964fa55f2d6704fe26586dfcc591a56c92ae2b7f91142e9873ac"]
	if !ok || b.Version != first || !b.Full || !b.Screenshots || !b.Look {
		t.Fatalf("0.2.44's line: %+v %v", b, ok)
	}
}

// A Chrome running 0.2.43 as the shipped list has it gets no full-scope step,
// whatever planque's setting: the call answers chrome_build_no_full and nothing
// reaches the Chrome. The same Chrome on 0.2.44 runs it. (A grant with a site
// list runs on any listed build: TestAFullGrantRunsOnlyOnABuildMarkedFull.)
// Plant: 0.2.43's line marked full.
func TestAFullGrantOnTheShippedPreFenceBuildIsRefused(t *testing.T) {
	shipped := shippedChromeBuilds(t)
	pre := shipped["4ab058444c85021563d81a0bb427b75007082462b45377f45cb9a2d3c40f1eaf"]
	fenced := shipped["6ffa544dcb2f964fa55f2d6704fe26586dfcc591a56c92ae2b7f91142e9873ac"]
	if pre.Version != "0.2.43" || fenced.Version != "0.2.44" {
		t.Fatalf("the shipped lines: %+v %+v", pre, fenced)
	}
	c := newChromeRig(t)
	full := c.fullGrant(t, []string{"shop.example"}, nil)
	c.answer = func(step map[string]any) (bool, map[string]any, string) {
		u, _ := step["url"].(string)
		return true, shopPage("rd_"+step["id"].(string), map[string]any{"url": u}), ""
	}
	c.online(t)
	runs := func(b ChromeBuild) {
		t.Helper()
		c.s.ChromeBuilds[releasedManifest] = b
		ctx := context.Background()
		var ch Chrome
		it, err := getDoc(ctx, c.s.KV, tenantPK(tenant), skChrome(c.r.chrome), &ch)
		if err != nil {
			t.Fatal(err)
		}
		ch.Running = &ChromeRunning{Version: b.Version, ManifestHash: releasedManifest}
		if err := putDoc(ctx, c.s.KV, store.Item{PK: it.PK, SK: it.SK}, ch, store.Cond{}); err != nil {
			t.Fatal(err)
		}
	}
	runs(pre)
	before := len(c.sent())
	if _, sc := c.call(full, browseOpen, map[string]any{"url": "https://news1.example/"}); code(sc) != CodeChromeBuildNoFull {
		t.Fatalf("a full grant on 0.2.43: %q, want %s", code(sc), CodeChromeBuildNoFull)
	}
	if len(c.sent()) != before {
		t.Fatal("a full-scope step reached a 0.2.43 Chrome")
	}
	runs(fenced)
	if _, sc := c.call(full, browseOpen, map[string]any{"url": "https://news2.example/"}); code(sc) != "" {
		t.Fatalf("a full grant on 0.2.44: %q", code(sc))
	}
}

func shippedChromeBuilds(t *testing.T) map[string]ChromeBuild {
	t.Helper()
	f, err := os.Open("../../deploy/chrome-builds.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	shipped, err := ChromeBuildsFrom(f)
	if err != nil {
		t.Fatal(err)
	}
	return shipped
}
