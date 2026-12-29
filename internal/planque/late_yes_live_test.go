package planque

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"github.com/kiff/planque/internal/fakes"
)

// Invariant: a yes that comes after the browser has gone sends what its person was shown, once, or nothing: planque, its worker and Chromium run together, on a page whose own script sends what stands in it
func TestALateYesOnTheRealWorkerSendsWhatWasShown(t *testing.T) {
	needsChromium(t)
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
			shop := newRealShop(t, shown)

			e := newBrowserEnv(t)
			e.s.Browser = shop.browser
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

			shop.serve(c.later)
			// The yes, eight minutes on: the browser it was asked on is gone.
			late := asked.Add(8 * time.Minute)
			back := e.clock(func() time.Time { return late })
			defer back()
			out, sc = e.callOn(g, "", "exc_late", late, browseAct, act())
			got := shop.arrived()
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

// Invariant: a quantity that a page's own script sends goes on a yes only where it's what the step typed into its field: planque, its worker and Chromium run together
func TestAScriptsQuantityOnTheRealWorkerIsTheOneThatWasTyped(t *testing.T) {
	needsChromium(t)
	for name, c := range map[string]struct {
		path  string
		sends []string
	}{
		"as it was typed":          {"/item/pen/script", []string{"qty=2"}},
		"ten times what was typed": {"/item/pen/script/ten", nil},
	} {
		for when, later := range map[string]time.Duration{"soon": time.Minute, "late": 3 * time.Hour} {
			t.Run(name+", "+when, func(t *testing.T) {
				at := "https://shop.example" + c.path
				_, pens := fakes.NewShopHandler()
				shop := newRealShop(t, "")
				shop.pages = pens
				e, g := newHandEnv(t)
				e.s.Browser = shop.browser
				asked := time.Now()
				out, sc := e.callAt(g, "run_a", asked, browseOpen, map[string]any{"url": at})
				if code(sc) != "" {
					t.Fatalf("open: %s", out)
				}
				page := sc["page"].(map[string]any)
				steps := []map[string]any{{"fill": refByLabel(page, "fields", "Quantity"), "value": "2", "label": "Quantity"},
					{"click": refByLabel(page, "controls", "Add to cart"), "label": "Add to cart", "submits": true}}
				args := map[string]any{"url": at, "read": sc["read"], "steps": steps}
				out, sc = e.callAt(g, "run_a", asked, browseAct, args)
				if waits := sc["state"] == "waits"; code(sc) != browser.CodeHeldSend || waits != (c.sends != nil) || len(shop.arrived()) != 0 {
					t.Fatalf("before the yes: %s %v, arrived %q", out, sc, shop.arrived())
				}
				steps[1]["form"] = map[string]any{"method": "post", "action": "https://shop.example/cart", "enctype": "application/x-www-form-urlencoded", "fields": map[string]int{"qty": 1}}
				yes := asked.Add(later)
				defer e.clock(func() time.Time { return yes })()
				out, sc = e.callOn(g, "run_a", "exc_cart", yes, browseAct, args)
				if got := shop.arrived(); !slices.Equal(got, c.sends) {
					t.Fatalf("after the yes: sent %q, want %q: %s %v", got, c.sends, out, sc)
				}
				if c.sends != nil && !strings.Contains(out, "Blue pen × 2: 2.50 EUR") {
					t.Fatalf("the cart after the yes: %s", out)
				}
			})
		}
	}
}

// Invariant: a number that a page's script sends and shows nowhere is said before the yes, goes on that yes alone, and the cart behind it opens again by the address that the taf was told, its key hidden: planque, its worker and Chromium run together
func TestAPackIsSaidBeforeTheYesAndItsCartOpensAgain(t *testing.T) {
	needsChromium(t)
	const at = "https://shop.example/item/pen/pack"
	for said, sends := range map[string][]string{"3": {"qty=3"}, "1": nil} {
		t.Run("a yes to "+said, func(t *testing.T) {
			_, pens := fakes.NewShopHandler()
			shop := newRealShop(t, "")
			shop.pages = pens
			e, g := newHandEnv(t)
			e.s.Browser = shop.browser
			asked := time.Now()
			out, sc := e.callAt(g, "run_a", asked, browseOpen, map[string]any{"url": at})
			if code(sc) != "" {
				t.Fatalf("open: %s", out)
			}
			step := map[string]any{"click": refByLabel(sc["page"].(map[string]any), "controls", "Add to cart"), "label": "Add to cart", "submits": true}
			args := map[string]any{"url": at, "read": sc["read"], "steps": []map[string]any{step}}
			out, sc = e.callAt(g, "run_a", asked, browseAct, args)
			raw, _ := json.Marshal(sc["form"])
			var form map[string]any
			_ = json.Unmarshal(raw, &form)
			if counts, _ := form["counts"].(map[string]any); code(sc) != browser.CodeHeldSend || sc["state"] != "waits" || len(counts) != 1 || counts["qty"] != "3" || len(shop.arrived()) != 0 {
				t.Fatalf("before the yes: %s %s, arrived %q", out, raw, shop.arrived())
			}
			form["counts"] = map[string]any{"qty": said}
			step["form"] = form
			out, sc = e.callOn(g, "run_a", "exc_cart", asked, browseAct, args)
			if got := shop.arrived(); !slices.Equal(got, sends) {
				t.Fatalf("after the yes: sent %q, want %q: %s %v", got, sends, out, sc)
			}
			if sends == nil {
				return
			}
			page, _ := sc["page"].(map[string]any)
			cart, _ := page["url"].(string)
			if !strings.Contains(out, "Blue pen × 3: 3.75 EUR") || strings.Contains(out, "cart_") || !strings.Contains(cart, "qty=3") || !strings.Contains(cart, "key=%5Bmasked%5D") {
				t.Fatalf("the cart at %q: %s", cart, out)
			}
			if out, sc = e.callAt(g, "run_a", asked, browseOpen, map[string]any{"url": cart}); code(sc) != "" || !strings.Contains(out, "Blue pen × 3: 3.75 EUR") || strings.Contains(out, "cart_") {
				t.Fatalf("the cart opened again: %s", out)
			}
		})
	}
}

// needsChromium skips a test where there's none, but in CI, where it must run:
// a green run is the test's pass, never a skip.
func needsChromium(t *testing.T) {
	t.Helper()
	if _, err := browserworker.ChromePath(""); err != nil {
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("no Chromium in CI: ", err)
		}
		t.Skip(err)
	}
}

// realShop is https://shop.example as the real worker opens it: it serves one
// page, or another shop's pages, and keeps the body of each POST that arrives.
type realShop struct {
	browser *browser.Client
	mu      sync.Mutex
	page    string
	pages   http.Handler // Serves in place of page, where it's set.
	got     []string
}

func newRealShop(t *testing.T, page string) *realShop {
	t.Helper()
	s := &realShop{page: page}
	shop := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch {
		case r.URL.Path == "/robots.txt" || r.URL.Path == "/favicon.ico":
			http.NotFound(rw, r)
		case r.Method == http.MethodPost:
			raw, _ := io.ReadAll(r.Body)
			body, _ := url.QueryUnescape(string(raw))
			s.got = append(s.got, body)
			if s.pages != nil {
				r.Body = io.NopCloser(bytes.NewReader(raw))
				s.pages.ServeHTTP(rw, r)
				return
			}
			_, _ = rw.Write([]byte(`<!doctype html><title>Sent</title><p>It's sent</p>`))
		case s.pages != nil:
			s.pages.ServeHTTP(rw, r)
		default:
			_, _ = rw.Write([]byte(s.page))
		}
	}))
	t.Cleanup(shop.Close)
	local := &browserworker.Local{Options: browserworker.Options{AllowLocal: true, NavigateWait: 20 * time.Second,
		Map: map[string]string{"shop.example:443": strings.TrimPrefix(shop.URL, "https://")},
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}}}
	sum := sha256.Sum256([]byte("worker-key"))
	api := httptest.NewServer((&browserworker.Server{Local: local, KeySHA256: hex.EncodeToString(sum[:]), Idle: time.Minute}).Handler())
	t.Cleanup(api.Close)
	s.browser = &browser.Client{URL: api.URL, Key: "worker-key"}
	return s
}

// serve makes page what the shop shows from now on.
func (s *realShop) serve(page string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.page = page
}

// arrived is each POST's body, in order.
func (s *realShop) arrived() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}
