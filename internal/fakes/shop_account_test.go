package fakes

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The deployed shop has an account: its orders ask for a sign-in, the form comes with its fake password so nobody types one,
// and behind it stand the orders, newest first, each on a page of its own. What a visitor types is nowhere in it.
func TestTheDeployedShopShowsItsOrdersToWhoeverIsSignedIn(t *testing.T) {
	s, h := NewShopHandler()
	var logged bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&logged, nil))
	srv := httptest.NewServer(h)
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	ask := func(form url.Values, path string) (string, string) {
		t.Helper()
		var res *http.Response
		var err error
		if form == nil {
			res, err = c.Get(srv.URL + path)
		} else {
			res, err = c.PostForm(srv.URL+path, form)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.Header.Get("Content-Security-Policy") != shopPolicy {
			t.Errorf("%s has the policy %q", path, res.Header.Get("Content-Security-Policy"))
		}
		return res.Request.URL.RequestURI(), string(body)
	}
	last := accountOrders[0]
	for _, path := range []string{"/orders", "/orders/" + last.number} {
		at, body := ask(nil, path)
		if at != "/login?next=orders" || !strings.Contains(body, "value=hunter2") || strings.Contains(body, last.number) {
			t.Fatalf("%s with nobody signed in: at %s, %s", path, at, body)
		}
	}
	// The answer itself holds nothing either, for whoever doesn't follow where it leads.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/orders", nil))
	if w.Code != http.StatusSeeOther || strings.Contains(w.Body.String(), last.number) {
		t.Fatalf("the orders with nobody signed in: %d %s", w.Code, w.Body.String())
	}
	if at, body := ask(url.Values{"user": {"ana@shop.example"}, "pass": {"wrong"}, "next": {"orders"}}, "/login"); at != "/login?next=orders" || strings.Contains(body, "ana") {
		t.Fatalf("a wrong password: at %s, %s", at, body)
	}
	at, body := ask(url.Values{"user": {"ana@shop.example"}, "pass": {"hunter2"}, "next": {"orders"}}, "/login")
	first, second := strings.Index(body, last.number), strings.Index(body, accountOrders[1].number)
	if at != "/orders" || first < 0 || second < first || strings.Contains(body, "ana@") {
		t.Fatalf("signed in: at %s, %s", at, body)
	}
	if _, body := ask(nil, "/orders/"+last.number); !strings.Contains(body, "Blue pen × 12, 15.00 EUR") || !strings.Contains(body, last.state) || !strings.Contains(body, `href="https://example.com/parcel?number=`+last.parcel+`"`) {
		t.Fatalf("the last order: %s", body)
	}
	if _, body := ask(nil, "/orders/1<b>x"); !strings.Contains(body, "no such order") || strings.Contains(body, "<b>") {
		t.Fatalf("an order that isn't there: %s", body)
	}
	if at, _ := ask(url.Values{}, "/logout"); at != "/" {
		t.Fatalf("signed out: at %s", at)
	}
	if at, _ := ask(nil, "/orders"); at != "/login?next=orders" {
		t.Fatalf("the orders once signed out: at %s", at)
	}
	if n := strings.Count(logged.String(), "signed_in=true"); n != 3 || strings.Contains(logged.String(), last.number) || strings.Contains(logged.String(), "ana") {
		t.Errorf("%d looks by somebody signed in, or a value, in the log: %s", n, logged.String())
	}
}

// A sign-in goes back to one of the shop's own two pages, never to an address that a link brought, and is kept 30 days in a
// cookie that no script reads and that goes over https alone where the shop is served so.
func TestTheShopsSignInGoesNowhereElseAndIsKept(t *testing.T) {
	_, h := NewShopHandler()
	for next, want := range map[string]string{"orders": "/orders", "": "/item/pen", "https://other.example/": "/item/pen", "//other.example": "/item/pen"} {
		r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"pass": {"hunter2"}, "next": {next}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Header().Get("Location"); got != want {
			t.Errorf("next %q leads to %q, want %q", next, got, want)
		}
		if got := w.Header().Get("Set-Cookie"); got != "session=signed-in; Path=/; Max-Age=2592000; HttpOnly; Secure; SameSite=Lax" {
			t.Errorf("the sign-in is kept as %q", got)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/login?next=https://other.example/", nil))
	if strings.Contains(w.Body.String(), "other.example") || strings.Contains(w.Body.String(), "name=next") {
		t.Errorf("the form carries an address it was given: %s", w.Body.String())
	}
}
