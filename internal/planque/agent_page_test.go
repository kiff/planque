package planque

import (
	"crypto/ed25519"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/browserworker"
	"github.com/kiff/planque/internal/webbotauth"
)

// The agent's public page says only what the code does: its token and
// origin as configured, its directory, the longest crawl-delay the hosted
// browser honours, the owner's Chrome's KIFF-User token and its robots.txt
// rule, and none of the rules not yet enforced here (a page budget). With
// no agent there's none.
func TestTheAgentPageSaysWhatTheCodeDoes(t *testing.T) {
	e := newEnv(t)
	get := func() (int, string, string) {
		w := httptest.NewRecorder()
		e.s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/agent", nil))
		b, _ := io.ReadAll(w.Result().Body)
		return w.Code, w.Header().Get("Content-Type"), string(b)
	}
	if code, _, _ := get(); code != 404 {
		t.Fatalf("no agent: %d", code)
	}
	signer, err := webbotauth.New("https://agent.example", ed25519.NewKeyFromSeed(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	e.s.Agent = signer
	code, ct, body := get()
	if code != 200 || !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("the page: %d %s", code, ct)
	}
	for _, want := range []string{
		"KIFF-agent/1 (+https://agent.example)",
		"https://agent.example" + webbotauth.DirectoryPath,
		"User-agent: KIFF-agent",
		"more than 60 seconds between pages",
		"at least a second apart",
		"including its Crawl-delay",
		"never reads a password",
		"support@kiff.dev", "security@kiff.dev", "Kiff Agents OÜ",
		"KIFF-User/1 (+https://agent.example)", "User-agent: KIFF-User",
		"Only that header says it", "a server error or doesn't answer", "no robots.txt allows every page",
		"Before tafs opens an address there", "A site's service worker sends without it", "every address on your site it's asked to open",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, not := range []string{"isn't marked as this agent", "on every request", "reached by a link or a redirect", "asks to slow down", "goes to no page", "20 pages", "3 seconds", "never sees a password", "never saves"} {
		if strings.Contains(body, not) {
			t.Errorf("the page says %q, which the code doesn't do yet", not)
		}
	}
	if agentMaxCrawlDelaySeconds*time.Second != browserworker.MaxCrawlDelay {
		t.Fatalf("the page says %d s; the hosted browser honours %s", agentMaxCrawlDelaySeconds, browserworker.MaxCrawlDelay)
	}
}

// A site's crawl-delay the call couldn't wait out reaches the taf as busy,
// with when to try again: a pause, never the browser being down.
func TestAPacedPageIsBusyWithRetryAfterNotDown(t *testing.T) {
	e := newEnv(t)
	r := e.s.browserDown(t.Context(), &Grant{ID: "grt_x"}, browseOpen, "the page couldn't be opened", errors.Join(&browser.PacedError{RetryAfter: 42}))
	sc := r["structuredContent"].(map[string]any)
	if sc["code"] != browser.CodeBrowserBusy || sc["retry_after"] != 42 || sc["sent"] != false || sc["refused_by"] != "connection" {
		t.Fatalf("a paced page: %v", sc)
	}
	r = e.s.browserDown(t.Context(), &Grant{ID: "grt_x"}, browseOpen, "the page couldn't be opened", errors.New("net::ERR_FAILED"))
	if r["structuredContent"].(map[string]any)["code"] != browser.CodeBrowserDown {
		t.Fatalf("a failed page: %v", r)
	}
}
