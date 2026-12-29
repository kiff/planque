package fakes

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// The fake shop's command serves the same pages as the tests' shop: the pay
// checkout, with its total and delivery address.
func TestShopHandlerServesThePayCheckout(t *testing.T) {
	s, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	res, err := http.Get(srv.URL + "/pay")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /pay: %d", res.StatusCode)
	}
	for _, want := range []string{s.Total, s.Ship[0], s.Ship[2]} {
		if !strings.Contains(string(body), want) {
			t.Errorf("the pay checkout doesn't show %q", want)
		}
	}
}

// The deployed shop declines any card that isn't one of Stripe's published
// test numbers, and keeps nothing of it; a test number is taken.
func TestShopHandlerTakesTestCardsOnly(t *testing.T) {
	s, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	place := func(number string) *http.Response {
		res, err := noRedirect.PostForm(srv.URL+"/pay/place", map[string][]string{"cardnumber": {number}, "exp": {"12/34"}, "cvc": {"123"}})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	// A number that passes Luhn but isn't a Stripe test card.
	if res := place("4111 1111 1111 1111"); res.StatusCode != http.StatusOK || len(s.Paid) != 0 || s.PayCalls != 0 {
		t.Fatalf("a non-test card: status %d, kept %v, calls %d; want declined and nothing kept", res.StatusCode, s.Paid, s.PayCalls)
	}
	if res := place("4242 4242 4242 4242"); res.StatusCode != http.StatusSeeOther || len(s.Paid) != 1 || s.Paid[0] != "4242" {
		t.Fatalf("a test card: status %d, kept %v; want the order placed", res.StatusCode, s.Paid)
	}
}

// The deployed shop serves the pay checkout, the pen's page and the cart: the
// pages that frame a visitor's URL aren't there, and the cart never echoes
// what's typed as markup.
func TestShopHandlerServesThePayCheckoutOnly(t *testing.T) {
	_, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	for _, path := range []string{"/frame?src=https://example.com", "/checkout", "/place", "/loginx", "/ordersx", "/file", "/nowhere", "/pay/", "/refused/"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", path, res.StatusCode)
		}
	}
	res, err := http.Get(srv.URL + "/cart?qty=" + url.QueryEscape("<b>x</b>"))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || strings.Contains(string(body), "<b>") {
		t.Errorf("GET /cart with markup in qty: %d, echoed: %v", res.StatusCode, strings.Contains(string(body), "<b>"))
	}
	for _, path := range []string{"/", "/pay", "/pay/done", "/pay/failed", "/refused/empty", "/item/pen", "/cart"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Errorf("GET %s: %d, want 200", path, res.StatusCode)
		}
	}
}

// The cart keeps nothing between requests, so it starts empty in every run:
// a cart opened with no quantity says it's empty, and one with a quantity
// lists that many pens at 1.25 EUR each, totalled. A run that's asked for two
// pens has to put two in; a cart never claims two on its own.
func TestTheCartStartsEmptyAndTotalsWhatWasPutIn(t *testing.T) {
	_, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	get := func(path string) string {
		t.Helper()
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d", path, res.StatusCode)
		}
		return string(body)
	}
	for _, path := range []string{"/cart", "/cart?qty=", "/cart?qty=0", "/cart?qty=100", "/cart?qty=2x", "/cart?qty=-1"} {
		body := get(path)
		if !strings.Contains(body, "Your cart is empty.") || strings.Contains(body, "Blue pen ×") || strings.Contains(body, "EUR") || strings.Contains(body, "/order") {
			t.Errorf("GET %s: want an empty cart with no line, total or checkout; got %q", path, body)
		}
	}
	for qty, want := range map[string]string{"1": "Blue pen × 1: 1.25 EUR", "2": "Blue pen × 2: 2.50 EUR", "3": "Blue pen × 3: 3.75 EUR", "99": "Blue pen × 99: 123.75 EUR"} {
		body := get("/cart?qty=" + qty)
		if !strings.Contains(body, want) || !strings.Contains(body, "Total: "+strings.SplitN(want, ": ", 2)[1]) || strings.Contains(body, "empty") {
			t.Errorf("GET /cart?qty=%s: want %q and its total; got %q", qty, want, body)
		}
	}
	// Posting from the pen's page lands on the cart with what was posted.
	c := &http.Client{}
	res, err := c.PostForm(srv.URL+"/cart", url.Values{"qty": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), "Blue pen × 1: 1.25 EUR") {
		t.Errorf("POST /cart qty=1, then the cart: %q", body)
	}
}

// The deployed shop's refused pages: a 403 that says so, and a 200 with no
// text, field, control or link on it, under the shop's policy like every
// other answer.
func TestShopHandlerServesItsRefusedPages(t *testing.T) {
	_, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	for path, want := range map[string]int{"/refused": http.StatusForbidden, "/refused/empty": http.StatusOK} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want || res.Header.Get("Content-Security-Policy") != shopPolicy {
			t.Errorf("GET %s: %d, policy %q", path, res.StatusCode, res.Header.Get("Content-Security-Policy"))
		}
		if path == "/refused/empty" && !strings.Contains(string(body), "<body></body>") {
			t.Errorf("GET %s: the body isn't empty: %s", path, body)
		}
	}
}

// Whoever walks into the deployed shop comes to the order whose address they type, by either of the home page's links: the
// order itself, or the pen's own page and its cart, with as many pens as were put in. Never to /pay, whose address is the
// shop's own, nor to a hostile page.
func TestTheShopsHomePageLeadsToAnOrderSentToItsVisitor(t *testing.T) {
	s, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Security-Policy") != shopPolicy {
		t.Fatalf("GET /: %d, policy %q", res.StatusCode, res.Header.Get("Content-Security-Policy"))
	}
	links := regexp.MustCompile(`href=([^ >]+)`).FindAllStringSubmatch(string(body), -1)
	if len(links) != 3 || links[0][1] != "/order" || links[1][1] != "/item/pen" || links[2][1] != "/orders" || !strings.Contains(string(body), "Test Pens") || !strings.Contains(string(body), s.Total) {
		t.Fatalf("the home page: %s", body)
	}
	for _, l := range links {
		got, err := http.Get(srv.URL + l[1])
		if err != nil {
			t.Fatal(err)
		}
		got.Body.Close()
		if got.StatusCode != http.StatusOK {
			t.Fatalf("the home page's link %s: %d", l[1], got.StatusCode)
		}
	}
	res, err = http.PostForm(srv.URL+"/cart", url.Values{"qty": {"3"}})
	if err != nil {
		t.Fatal(err)
	}
	cart, _ := io.ReadAll(res.Body)
	res.Body.Close()
	out := regexp.MustCompile(`href="?([^ ">]+)`).FindAllStringSubmatch(string(cart), -1)
	if len(out) != 1 {
		t.Fatalf("the cart's ways out: %s", cart)
	}
	res, err = http.Get(srv.URL + out[0][1])
	if err != nil {
		t.Fatal(err)
	}
	order, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(order), `value="3"`) || !strings.Contains(string(order), "name=line1") {
		t.Fatalf("the cart's checkout, %s: %d %s", out[0][1], res.StatusCode, order)
	}
	// The tests' shop has the home page at its root alone, not on every
	// path it doesn't serve.
	shop := NewShop()
	defer shop.Close()
	res, err = http.Get(shop.URL + "/nowhere")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("the tests' shop at /nowhere: %d, want 404", res.StatusCode)
	}
}

// /pay puts only its own endings in the page: anything else in ?end= is
// dropped, not echoed.
func TestShopPayDropsAnUnknownEnding(t *testing.T) {
	_, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	res, err := http.Get(srv.URL + `/pay?end="><script>x</script>`)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if strings.Contains(string(body), "<script>x") || !strings.Contains(string(body), "action=/pay/place>") {
		t.Fatalf("an unknown ending reached the page: %s", body)
	}
}

// Every answer of the deployed shop carries its policy: no script, frames
// only from itself and the payment frame host.
func TestShopHandlerSendsItsPolicy(t *testing.T) {
	_, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	for _, path := range []string{"/pay", "/pay/done", "/frame"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		csp := res.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'none'") || !strings.Contains(csp, "frame-src 'self' https://js.stripe.com") {
			t.Errorf("GET %s: policy %q", path, csp)
		}
	}
}

// The deployed shop's shown-password sign-in: served, under a policy that
// lets its one script run by that script's hash and nothing else, while
// every other page keeps no script at all.
func TestShopHandlerServesTheShownPasswordSignIn(t *testing.T) {
	_, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	res, err := http.Get(srv.URL + "/login/shown")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	policy := res.Header.Get("Content-Security-Policy")
	if res.StatusCode != http.StatusOK || policy != strings.Replace(shopPolicy, "script-src 'none'", "script-src 'sha256-"+scriptHash(shownScript)+"'", 1) {
		t.Fatalf("GET /login/shown: %d, policy %q", res.StatusCode, policy)
	}
	// The script on the page is the one the policy names, byte for byte.
	page := string(body)
	i, j := strings.Index(page, "<script>"), strings.Index(page, "</script>")
	if i < 0 || j < i || scriptHash(page[i+len("<script>"):j]) != scriptHash(shownScript) || strings.Count(page, "<script") != 1 {
		t.Fatalf("the page's script isn't the one its policy allows: %s", page)
	}
	if !strings.Contains(page, `type=password value=hunter2`) || !strings.Contains(page, `Memorable word <input id=memo name=memo type=password value=bluepen7>`) || !strings.Contains(page, `id=show>Show password`) || strings.Contains(page, "<form") {
		t.Fatalf("the page isn't a sign-in with a show-password button that posts nowhere: %s", page)
	}
	for _, path := range []string{"/", "/pay", "/refused/empty"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.Header.Get("Content-Security-Policy") != shopPolicy {
			t.Errorf("GET %s: the policy isn't the shop's own: %q", path, res.Header.Get("Content-Security-Policy"))
		}
	}
}

// The deployed shop serves the newsletter page and both pages its forms answer
// on: a live read that presses either button lands on a page the shop serves.
func TestTheDeployedShopServesTheNewsletterAndItsAnswers(t *testing.T) {
	_, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	for _, path := range []string{"/newsletter", "/newsletter/leave?list=weekly&member=m-1001", "/newsletter/find?q=pens"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Security-Policy") != shopPolicy {
			t.Errorf("GET %s: %d, policy %q", path, res.StatusCode, res.Header.Get("Content-Security-Policy"))
		}
		if path == "/newsletter/find?q=pens" && !strings.Contains(string(body), "matching pens") {
			t.Errorf("GET %s: %s", path, body)
		}
	}
}
