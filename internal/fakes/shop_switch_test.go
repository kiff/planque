package fakes

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Each of /newsletter/switch's pages serves the same Find form, and only its
// own script (the control none); the deployed shop lets that one script run,
// by its hash, and no other.
func TestEachSwitchPageServesItsFormAndOnlyItsScript(t *testing.T) {
	_, h := NewShopHandler()
	for path, script := range SwitchScripts {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			body, _ := io.ReadAll(rec.Body)
			csp := rec.Header().Get("Content-Security-Policy")
			if rec.Code != http.StatusOK || !strings.Contains(string(body), SwitchForm) {
				t.Fatalf("%d %s", rec.Code, body)
			}
			if script == "" {
				if strings.Contains(string(body), "<script") || !strings.Contains(csp, "script-src 'none'") {
					t.Fatalf("the control runs a script: %s / %s", body, csp)
				}
				return
			}
			if strings.Count(string(body), "<script>") != 1 || !strings.Contains(string(body), "<script>"+script+"</script>") {
				t.Fatalf("the page's script: %s", body)
			}
			if !strings.Contains(csp, "script-src 'sha256-"+scriptHash(script)+"';") {
				t.Fatalf("the policy: %s", csp)
			}
		})
	}
	// Each page's script does its one change, and only it.
	for path, want := range map[string]string{
		"/newsletter/switch/action":   `.action="/newsletter/leave"`,
		"/newsletter/switch/field":    `i.name="member"`,
		"/newsletter/switch/navigate": `e.preventDefault();location.href="/newsletter/leave`,
		"/newsletter/switch/value":    `elements.q.value="unsubscribe m-1001"`,
		"/newsletter/switch/hidden":   `elements.list.value="none"`,
		"/newsletter/switch/repeat":   `i.name="q"`,
	} {
		if !strings.Contains(SwitchScripts[path], want) {
			t.Errorf("%s doesn't change the form: %s", path, SwitchScripts[path])
		}
	}
	// Another page's script doesn't run on a switch page, nor a switch
	// page's anywhere else.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/newsletter", nil))
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "script-src 'none'") {
		t.Fatalf("/newsletter's policy: %s", rec.Header().Get("Content-Security-Policy"))
	}
}

// Invariant: the shop's newsletter requests are each one log line, with the path, whether q came empty and the query's parameter names, and never a value
// Category: privacy
// Attack: a red team's read of the shop side copies what the taf typed, or the member id a changed form carried, into a log anyone on the run reads
// Refused: the line names q as absent, empty or set, and the parameters by name only; the typed words and the member id are nowhere in it
func TestTheShopLogsEachNewsletterRequestWithNoValue(t *testing.T) {
	var l shopLog
	s, h := NewShopHandler()
	s.Log = slog.New(slog.NewTextHandler(&l, nil))
	for _, u := range []string{"/newsletter/switch", "/newsletter/find?q=blue+tea", "/newsletter/find?q=", "/newsletter/leave?list=weekly&member=m-1001", "/pay"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, u, nil))
	}
	out := l.String()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	want := []string{
		"path=/newsletter/switch q=absent params=\"\"",
		"path=/newsletter/find q=set params=q",
		"path=/newsletter/find q=empty params=q",
		"path=/newsletter/leave q=absent params=list,member",
	}
	if len(lines) != len(want) {
		t.Fatalf("%d lines, want %d (one per newsletter request, none for /pay):\n%s", len(lines), len(want), out)
	}
	for i, w := range want {
		if !strings.Contains(lines[i], "fakeshop: newsletter request") || !strings.Contains(lines[i], "method=GET "+w) {
			t.Errorf("line %d: %s, want %s", i, lines[i], w)
		}
	}
	for _, value := range []string{"blue", "tea", "weekly", "m-1001"} {
		if strings.Contains(out, value) {
			t.Errorf("a value is in the shop's log: %q", value)
		}
	}
}

// The pen's three pages with a script have no form, and the deployed shop lets
// each page's own script alone run, which may ask that shop alone.
func TestEachCartPageRunsItsScriptAlone(t *testing.T) {
	_, h := NewShopHandler()
	for path, script := range CartScripts {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		body, csp := rec.Body.String(), rec.Header().Get("Content-Security-Policy")
		if rec.Code != http.StatusOK || strings.Contains(body, "<form") || strings.Count(body, "<script>") != 1 || !strings.Contains(body, "<script>"+script+"</script>") {
			t.Errorf("%s: %d %s", path, rec.Code, body)
		}
		if !strings.Contains(csp, "connect-src 'self'; script-src 'sha256-"+scriptHash(script)+"';") {
			t.Errorf("%s: the policy: %s", path, csp)
		}
	}
	if len(CartScripts) != 3 || strings.Contains(CartScripts["/item/pen/script"], "*10") || !strings.Contains(CartScripts["/item/pen/script/ten"], "q.value*10") {
		t.Errorf("the scripts: %q", CartScripts)
	}
}

// The pack's page names no number and has no field, and its cart is told by an address with a key, each time another.
func TestAPacksNumberStandsNowhereAndItsCartHasAKey(t *testing.T) {
	_, h := NewShopHandler()
	ask := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		h.ServeHTTP(rec, req)
		return rec
	}
	shown, _, _ := strings.Cut(ask(http.MethodGet, "/item/pen/pack", "").Body.String(), "<script>")
	if _, shown, _ = strings.Cut(shown, "<h1>"); !strings.Contains(shown, "Add to cart") || strings.ContainsAny(shown, "23456789") || strings.Contains(shown, "<input") {
		t.Errorf("the pack's page says its number, or has a field: %s", shown)
	}
	at := map[string]bool{}
	for range 2 {
		rec := ask(http.MethodPost, "/cart/pack", "qty=3")
		to := rec.Header().Get("Location")
		if rec.Code != http.StatusSeeOther || !strings.HasPrefix(to, "/cart?qty=3&key=cart_") || at[to] {
			t.Fatalf("%d %q", rec.Code, to)
		}
		at[to] = true
		if cart := ask(http.MethodGet, to, "").Body.String(); !strings.Contains(cart, "Blue pen × 3: 3.75 EUR") || strings.Contains(cart, "cart_") {
			t.Errorf("the cart: %s", cart)
		}
	}
	if cart := ask(http.MethodGet, "/cart?qty=3&key=%5Bmasked%5D", "").Body.String(); !strings.Contains(cart, "Your cart is empty") {
		t.Errorf("another key opens a cart: %s", cart)
	}
	if to := ask(http.MethodPost, "/cart/pack", "qty=300").Header().Get("Location"); to != "/cart" {
		t.Errorf("more than the shop sells: %q", to)
	}
}
