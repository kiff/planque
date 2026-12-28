package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/browserworker"
)

// Invariant: a yes that comes after the browser has gone sends what its person was shown, once, or nothing: planque, its worker and Chromium run together, on a page whose own script sends what stands in it
func TestALateYesOnTheRealWorkerSendsWhatWasShown(t *testing.T) {
	if _, err := browserworker.ChromePath(""); err != nil {
		// In CI it must run, so a green run is this test's pass, never a skip.
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("no Chromium in CI: ", err)
		}
		t.Skip(err)
	}
	// mail is a mail being written, in a plain form.
	mail := func(above, text, copyTo, loose string) string {
		return `<!doctype html><title>Mail</title>` + above + `<input type=hidden id=folder value="` + loose + `">` +
			`<form method=post action=/send><input name=to aria-label=To value=ana><input type=hidden name=copy_to value="` + copyTo + `">` +
			`<textarea name=body aria-label=Message>` + text + `</textarea><button>Send</button></form>`
	}
	// A page that writes into its form as it's sent: nobody was shown that.
	const writes = `<script>document.forms[0].addEventListener('submit', e => { e.target.copy_to.value = 'bob' })</script>`
	shown := mail("", "See you at ten", "", "sent")
	const sent = "to=ana&copy_to=&body=See you at ten"
	for name, c := range map[string]struct {
		later string
		sends string
	}{
		"nothing changed":            {shown, sent},
		"a line came in above":       {mail("<p>Two new messages</p><button>Read them</button>", "See you at ten", "", "sent"), sent},
		"the mail's text":            {mail("", "Cancel it all", "", "sent"), ""},
		"a hidden field":             {mail("", "See you at ten", "bob", "sent"), ""},
		"a hidden field of no form":  {mail("", "See you at ten", "", "everybody"), ""},
		"the text, on a moved page":  {mail("<button>Read them</button>", "Cancel it all", "", "sent"), ""},
		"the page writes into it":    {shown + writes, ""},
		"the page is another by now": {`<!doctype html><title>Mail</title><p>You're signed out</p>`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			page, got := shown, []string(nil)
			shop := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				rw.Header().Set("Content-Type", "text/html; charset=utf-8")
				switch {
				case r.URL.Path == "/robots.txt" || r.URL.Path == "/favicon.ico":
					http.NotFound(rw, r)
				case r.Method == http.MethodPost:
					raw, _ := io.ReadAll(r.Body)
					body, _ := url.QueryUnescape(string(raw))
					got = append(got, body)
					_, _ = rw.Write([]byte(`<!doctype html><title>Mail</title><p>It's sent</p>`))
				default:
					_, _ = rw.Write([]byte(page))
				}
			}))
			defer shop.Close()
			local := &browserworker.Local{Options: browserworker.Options{AllowLocal: true, NavigateWait: 20 * time.Second,
				Map: map[string]string{"shop.example:443": strings.TrimPrefix(shop.URL, "https://")},
				Resolve: func(context.Context, string) ([]netip.Addr, error) {
					return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
				}}}
			sum := sha256.Sum256([]byte("worker-key"))
			api := httptest.NewServer((&browserworker.Server{Local: local, KeySHA256: hex.EncodeToString(sum[:]), Idle: time.Minute}).Handler())
			defer api.Close()

			e := newBrowserEnv(t)
			e.s.Browser = &browser.Client{URL: api.URL, Key: "worker-key"}
			g := e.connect()
			asked := time.Now()
			out, sc := e.callAt(g, "", asked, browseOpen, map[string]any{"url": "https://shop.example/mail"})
			if code(sc) != "" {
				t.Fatalf("open: %s", out)
			}
			at := sc["page"].(map[string]any)
			send := refByLabel(at, "controls", "Send")
			act := func() map[string]any {
				return map[string]any{"url": "https://shop.example/mail", "read": sc["read"], "steps": []map[string]any{{"click": send, "label": "Send", "submits": true, "form": formOf(at, send)}}}
			}

			mu.Lock()
			page = c.later
			mu.Unlock()
			// The yes, eight minutes on: the browser it was asked on is gone.
			late := asked.Add(8 * time.Minute)
			back := e.clock(func() time.Time { return late })
			defer back()
			out, sc = e.callOn(g, "", "exc_late", late, browseAct, act())
			mu.Lock()
			defer mu.Unlock()
			if c.sends == "" {
				// The page that writes into its form reads as it did: the form's
				// own hold stops that one as it's sent.
				if code(sc) != browser.CodePageChanged && !strings.Contains(out, browser.CodeFormMismatch) || len(got) != 0 {
					t.Fatalf("sent %q, answered %s", got, out)
				}
				return
			}
			if code(sc) != "" || !slices.Equal(got, []string{c.sends}) {
				t.Fatalf("sent %q, want %q once: %s", got, c.sends, out)
			}
		})
	}
}
