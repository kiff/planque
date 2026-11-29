package browserworker

import (
	"strings"
	"testing"
	"time"
)

// robots.txt as RFC 9309 reads it: the agent's own group, else "*"; the
// longest match decides, an allow wins a tie; "*" and "$" in patterns; and
// the group's crawl-delay.
func TestRobotsRulesAreReadAsRFC9309Says(t *testing.T) {
	txt := `# a shop
User-agent: *
Disallow: /checkout
Disallow: /*.pdf$
Allow: /checkout/help
Crawl-delay: 2

User-agent: OtherBot
Disallow: /

User-agent: kiff-agent
User-agent: AnotherBot
Disallow: /account
Allow: /account/public
Crawl-delay: 0.5
`
	mine := parseRobots(strings.NewReader(txt), "KIFF-agent")
	for path, want := range map[string]bool{
		"/account": false, "/account/orders": false, "/account/public/x": true,
		"/checkout": true, // the agent's group has no /checkout rule
		"/":         true, "/robots.txt": true,
	} {
		if got := mine.allows(path); got != want {
			t.Errorf("agent's group, %s: %v, want %v", path, got, want)
		}
	}
	if mine.delay != 500*time.Millisecond {
		t.Errorf("agent's crawl-delay %v", mine.delay)
	}
	star := parseRobots(strings.NewReader(txt), "SomeoneElse")
	for path, want := range map[string]bool{
		"/checkout": false, "/checkout/pay": false, "/checkout/help": true, "/checkout/help/x": true,
		"/a/b.pdf": false, "/a/b.pdf?x=1": true, "/a/b.pdfx": true, "/": true,
	} {
		if got := star.allows(path); got != want {
			t.Errorf("* group, %s: %v, want %v", path, got, want)
		}
	}
	if star.delay != 2*time.Second {
		t.Errorf("* crawl-delay %v", star.delay)
	}
	// No robots.txt, an empty one, or rules before any user-agent: all allowed.
	for _, txt := range []string{"", "Disallow: /\n", "User-agent: *\n"} {
		if r := parseRobots(strings.NewReader(txt), "KIFF-agent"); !r.allows("/anything") {
			t.Errorf("%q disallowed", txt)
		}
	}
	if r := parseRobots(strings.NewReader("User-agent: *\nDisallow: /\n"), "KIFF-agent"); r.allows("/") || r.allows("/x") {
		t.Error("Disallow: / allowed something")
	}
}
