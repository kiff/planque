package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// Invariant: planque's own browser never opens a sensitive site or one of ours, whoever listed it and whenever; the owner's
// Chrome keeps its own way, a yes for that one site
// Category: authority
// Attack: a taf asks for a bank's site and its person approves the connection as any other; or a connection from before has one
// Refused: when it's asked for, when the sites are changed, at each open, and on the page a listed site leads to
func TestPlanquesBrowserOpensNoClosedSite(t *testing.T) {
	closed := []string{"wise.com", "app.wise.com", "bank.shop.example", "1password.com", "kiff.dev"}
	for _, site := range closed {
		if browser.HostedClosed(site) == "" {
			t.Errorf("%s isn't closed", site)
		}
		ask := func(driver string) string {
			_, _, _, msg := browserAsk(&BrowserRequest{Sites: []string{"shop.example", site}, Driver: driver}, nil, false, false, false, false)
			return msg
		}
		if msg := ask(""); !strings.Contains(msg, site) {
			t.Errorf("%s asked for: %q", site, msg)
		}
		if msg := ask(DriverExtension); strings.Contains(msg, "never opens") {
			t.Errorf("%s asked for in the owner's Chrome: %q", site, msg)
		}
	}
	for _, open := range []string{"shop.example", "bankside.example", "mail.google.com", "riverbank-hotel.example"} {
		if why := browser.HostedClosed(open); why != "" {
			t.Errorf("%s is closed: %s", open, why)
		}
	}
	e := newBrowserEnv(t)
	g := e.connect()
	g.Request.Browser.Sites = append(g.Request.Browser.Sites, "wise.com") // listed before they were closed
	before := e.b.Sessions
	for _, u := range []string{"https://wise.com/home", "https://WISE.com./home", "https://bank.shop.example/"} {
		if out, sc := e.call(g, "browse_open", map[string]any{"url": u}); code(sc) != browser.CodeSiteBlocked || sc["sent"] != false {
			t.Errorf("%s: %s", u, out)
		}
	}
	if e.b.Sessions != before {
		t.Error("a closed site started a browser")
	}
	if c, _ := hostedAllowed("https://bank.shop.example/landed", []string{"shop.example"}); c != browser.CodeSiteBlocked {
		t.Errorf("a page a listed site led to: %q", c)
	}
	if c, _ := grantAllowed(&Grant{Request: Request{Browser: &BrowserRequest{Driver: DriverExtension, Sites: []string{"wise.com"}}}}, "https://wise.com/"); c != "" {
		t.Errorf("the owner's Chrome: %q", c)
	}
}
