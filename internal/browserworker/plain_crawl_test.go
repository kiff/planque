package browserworker

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// A site whose robots.txt asks for a longer pause than the agent keeps is
// closed to a plain read, and says so as its own code: not a robots.txt
// refusal, which tells the taf the site said no. The page isn't fetched.
func TestAPlainReadOfASiteThatAsksTooLongAPauseIsClosedNotRefused(t *testing.T) {
	sh := newPlainShop(t)
	sh.html("/pen", plainProductPage)
	sh.mu.Lock()
	sh.robots = "User-agent: *\nCrawl-delay: 61\nAllow: /\n"
	sh.mu.Unlock()
	l, _ := plainLocal(t, sh)
	_, err := plainRead(t, l, []string{"shop.test"}, "https://shop.test/pen")
	if code := plainCode(err); code != browser.CodePlainPacedClosed {
		t.Fatalf("a 61 s crawl-delay: %q (%v), want %s", code, err, browser.CodePlainPacedClosed)
	}
	paths, _ := sh.requests()
	for _, p := range paths {
		if strings.HasSuffix(p, "/pen") {
			t.Fatalf("the page was fetched: %v", paths)
		}
	}
}
