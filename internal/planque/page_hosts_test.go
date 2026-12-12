package planque

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/words"
)

// withPageHosts runs a test on this list in place of page_hosts.txt.
func withPageHosts(t *testing.T, txt string) {
	t.Helper()
	m, err := pageHostsFrom(txt)
	if err != nil {
		t.Fatal(err)
	}
	was := pageHostList
	pageHostList = m
	t.Cleanup(func() { pageHostList = was })
}

// The reviewed list is read as it stands: the embedded one, and each line's
// rules.
func TestThePageHostListIsReadAndChecked(t *testing.T) {
	if _, err := pageHostsFrom(pageHostsTXT); err != nil {
		t.Fatalf("page_hosts.txt: %v", err)
	}
	m, err := pageHostsFrom("# a comment\nshop.example  cdn.example consent.example # its two\n\nother.example img.other-cdn.example\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(m["shop.example"], ",") != "cdn.example,consent.example" || len(m["other.example"]) != 1 {
		t.Fatalf("read: %v", m)
	}
	for _, bad := range []string{
		"shop.example",                                   // no hosts
		"shop.example https://cdn.example",               // not a host name
		"shop.example 169.254.170.2",                     // an address
		"shop.example img.shop.example",                  // the site's own
		"shop.example on.aws",                            // a shared cloud name
		"shop.example eu-west-1.on.aws",                  // a parent of one
		"shop.example us-west-2.on.aws",                  // any region's, by shape
		"shop.example s3.amazonaws.com",                  // an AWS service's name
		"shop.example co.uk",                             // a public suffix
		"shop.example challenges.cloudflare.com",         // a bot check
		"shop.example www.google.com",                    // reCAPTCHA's
		"shop.example js.datadome.co",                    // a bot check
		"shop.example a.example\nshop.example b.example", // twice
	} {
		if _, err := pageHostsFrom(bad); err == nil {
			t.Errorf("%q read as a page-hosts line", bad)
		}
	}
}

// A site's entry, or its parent's, is what a grant's sites take.
func TestASiteTakesItsOwnAndItsParentsEntry(t *testing.T) {
	withPageHosts(t, "shop.example cdn.example\nother.example img.example\n")
	if got := pageHostsOf([]string{"www.shop.example"}); strings.Join(got, ",") != "cdn.example" {
		t.Errorf("www under the site: %v", got)
	}
	if got := pageHostsOf([]string{"shop.example", "other.example"}); strings.Join(got, ",") != "cdn.example,img.example" {
		t.Errorf("both: %v", got)
	}
	if got := pageHostsOf([]string{"example.shop"}); got != nil {
		t.Errorf("a site with no entry: %v", got)
	}
}

// A hosted grant's request carries its sites' page hosts, set by planque
// (never by the ask), and the owner's words name them; its sessions get them
// while the list still gives them, and only from a worker that takes them.
func TestAHostedGrantTakesItsSitesPageHostsAsApproved(t *testing.T) {
	withPageHosts(t, "shop.example cdn.example consent.example\n")
	e := newBrowserEnv(t)

	// The ask's own page hosts are dropped for the list's.
	b, _, _, msg := browserAsk(&BrowserRequest{Sites: []string{"shop.example"}, Currency: "EUR", PageHosts: []string{"evil.example"}}, nil, false, false, false, false)
	if b == nil || strings.Join(b.PageHosts, ",") != "cdn.example,consent.example" {
		t.Fatalf("the ask's page hosts: %v %s", b, msg)
	}
	asked := e.connect()
	if got := asked.Request.Browser.PageHosts; strings.Join(got, ",") != "cdn.example,consent.example" {
		t.Fatalf("the request's page hosts: %v", got)
	}

	// The words name each one, after what it may do.
	text := browserText(words.Approve("en"), asked.Request)
	line := "Pages on these sites also load files from: cdn.example, consent.example (images, scripts, styles, fonts, media, and the page's own reads). Only files are fetched there: no page is opened there, no form is sent, and nothing is uploaded to them."
	if !strings.Contains(text, line) || strings.Index(text, line) < strings.Index(text, "• ") {
		t.Fatalf("the words: %s", text)
	}
	if de := browserText(words.Approve("de"), asked.Request); !strings.Contains(de, "cdn.example, consent.example") {
		t.Fatalf("German words: %s", de)
	}

	g := asked
	if _, sc := e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem}); sc != nil && code(sc) != "" {
		t.Fatalf("open: %v", sc)
	}
	if got := e.b.PageHosts[len(e.b.PageHosts)-1]; strings.Join(got, ",") != "cdn.example,consent.example" {
		t.Fatalf("the session's page hosts: %v", got)
	}

	// A host taken off the list stops at once, without asking again.
	withPageHosts(t, "shop.example cdn.example\n")
	e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if got := e.b.PageHosts[len(e.b.PageHosts)-1]; strings.Join(got, ",") != "cdn.example" {
		t.Fatalf("after one left the list: %v", got)
	}

	// A worker older than page hosts gets none, and the page opens as before.
	e.b.OldContract = true
	e.s.worker = workerCheck{}
	e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if got := e.b.PageHosts[len(e.b.PageHosts)-1]; got != nil {
		t.Fatalf("an older worker was given page hosts: %v", got)
	}
}

// A grant approved before its site had an entry gets none: a page host is
// reached only once the owner's words named it.
func TestAGrantApprovedWithoutPageHostsGetsNone(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	withPageHosts(t, "shop.example cdn.example\n")
	e.call(g, browseOpen, map[string]any{"url": fakes.ShopItem})
	if got := e.b.PageHosts[len(e.b.PageHosts)-1]; got != nil {
		t.Fatalf("page hosts the owner never saw: %v", got)
	}
	if text := browserText(words.Approve("en"), g.Request); strings.Contains(text, "also load files") {
		t.Fatalf("words name page hosts it hasn't: %s", text)
	}
}

// The owner's Chrome loads pages as the owner does: no page hosts.
func TestTheOwnersChromeTakesNoPageHosts(t *testing.T) {
	withPageHosts(t, "shop.example cdn.example\n")
	b := &BrowserRequest{Sites: []string{"shop.example"}, Driver: DriverExtension, Chrome: "chr_" + strings.Repeat("a", 22)}
	got, _, _, msg := browserAsk(b, nil, false, false, false, false)
	if got == nil {
		t.Skipf("the extension ask was refused here: %s", msg)
	}
	if len(got.PageHosts) != 0 {
		t.Fatalf("the owner's Chrome took page hosts: %v", got.PageHosts)
	}
	g := &Grant{ID: "grt_x", Request: Request{Browser: &BrowserRequest{Sites: []string{"shop.example"}, Driver: DriverExtension, PageHosts: []string{"cdn.example"}}}}
	if hosts := (&Server{}).pageHostsFor(context.Background(), g); hosts != nil {
		t.Fatalf("an extension grant's session got page hosts: %v", hosts)
	}
}
