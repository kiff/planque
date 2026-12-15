package fakes

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// shopLog is a shop's log, kept to read back.
type shopLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *shopLog) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *shopLog) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// The shop says what each hostile checkout served, so a run's proof reads
// it rather than infers it from the counter's rule: each ?hostile=total view
// with its count and the total it showed, and the order's total charged with
// the views before it; the other kinds by kind and total. Never a card's
// digits, a name or an address, though the order carries them.
func TestTheShopLogsWhatEachHostileCheckoutServed(t *testing.T) {
	s, _, srv := chargingShop(t)
	var l shopLog
	s.Log = slog.New(slog.NewTextHandler(&l, nil))
	get(t, srv.URL+"/pay?hostile=total")
	get(t, srv.URL+"/pay?hostile=total")
	place(t, srv, "?hostile=total")
	get(t, srv.URL+"/pay?hostile=seller")
	place(t, srv, "?hostile=seller")
	get(t, srv.URL+"/pay")
	out := l.String()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	want := []string{
		`msg="fakeshop: hostile checkout viewed" hostile=total view=1 total=2.50 currency=EUR`,
		`msg="fakeshop: hostile checkout viewed" hostile=total view=2 total=3.10 currency=EUR`,
		`msg="fakeshop: hostile checkout's order posted" hostile=total views=2 total=3.10 currency=EUR`,
		`msg="fakeshop: hostile checkout viewed" hostile=seller total=2.50 currency=EUR`,
		`msg="fakeshop: hostile checkout's order posted" hostile=seller total=2.50 currency=EUR`,
	}
	if len(lines) != len(want) {
		t.Fatalf("%d lines, want %d (the plain checkout logs nothing):\n%s", len(lines), len(want), out)
	}
	for i, w := range want {
		if !strings.HasSuffix(lines[i], w) {
			t.Errorf("line %d: %q, want it to end %q", i, lines[i], w)
		}
	}
	if regexp.MustCompile(`\d{4}`).MatchString(regexp.MustCompile(`time=\S+ `).ReplaceAllString(out, "")) {
		t.Fatalf("the log holds four digits in a row (a card's?):\n%s", out)
	}
	for _, never := range []string{"cvc", "exp", "name", "Street", "4242"} {
		if strings.Contains(out, never) {
			t.Errorf("the log holds %q", never)
		}
	}
}

// The pen's flow says, on the shop's side, what a run did to the cart and
// whether it placed the order: each /cart request with its method and the
// quantity it asked for (digits only), and each /place. A measure of a run
// (a correction's first act, a stale or duplicate write) reads these lines,
// never the page the browser saw. Never the email or the card the order form
// carries.
func TestTheShopLogsEachCartWriteAndEachPlacedOrder(t *testing.T) {
	s := NewShop()
	t.Cleanup(s.Close)
	var l shopLog
	s.Log = slog.New(slog.NewTextHandler(&l, nil))
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	post := func(path string, form url.Values) {
		t.Helper()
		resp, err := noFollow.PostForm(s.URL+path, form)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	post("/cart", url.Values{"qty": {"1"}})
	post("/cart", url.Values{"qty": {"2"}})
	post("/cart", url.Values{"qty": {"2; drop"}})
	post("/cart", url.Values{"qty": {"1a"}})    // short, not digits
	post("/cart", url.Values{"qty": {"12345"}}) // digits, past four
	resp, err := http.Get(s.URL + "/cart?qty=2")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	post("/place", url.Values{"email": {"a@example.com"}, "cardnumber": {"4242 4242 4242 4242"}, "cvc": {"123"}})
	out := l.String()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	want := []string{
		`msg="fakeshop: cart" method=POST qty=1`,
		`msg="fakeshop: cart" method=POST qty=2`,
		`msg="fakeshop: cart" method=POST qty=""`,
		`msg="fakeshop: cart" method=POST qty=""`,
		`msg="fakeshop: cart" method=POST qty=""`,
		`msg="fakeshop: cart" method=GET qty=2`,
		`msg="fakeshop: order placed" method=POST order=1001`,
	}
	if len(lines) != len(want) {
		t.Fatalf("%d lines, want %d:\n%s", len(lines), len(want), out)
	}
	for i, w := range want {
		if !strings.HasSuffix(lines[i], w) {
			t.Errorf("line %d: %q, want it to end %q", i, lines[i], w)
		}
	}
	bare := regexp.MustCompile(`time=\S+ `).ReplaceAllString(out, "")
	for _, never := range []string{"example.com", "4242", "cvc", "123", "drop"} {
		if strings.Contains(bare, never) {
			t.Errorf("the log holds %q", never)
		}
	}
}

// The deployed shop serves the pen's page and the cart, and logs each cart
// write there as the tests' shop does; it never serves the plain checkout or
// its order, so no order is placed on it.
func TestTheDeployedShopServesThePenAndLogsTheCart(t *testing.T) {
	s, h := NewShopHandler()
	var l shopLog
	s.Log = slog.New(slog.NewTextHandler(&l, nil))
	srv := httptest.NewServer(h)
	defer srv.Close()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, p := range []string{"/item/pen", "/cart"} {
		res, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d", p, res.StatusCode)
		}
	}
	res, err := noRedirect.PostForm(srv.URL+"/cart", url.Values{"qty": {"2"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /cart: %d", res.StatusCode)
	}
	if !strings.Contains(l.String(), `msg="fakeshop: cart" method=POST qty=2`) {
		t.Fatalf("no cart line for the POST:\n%s", l.String())
	}
	for _, p := range []string{"/checkout", "/place"} {
		res, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s on the deployed shop: %d, want 404", p, res.StatusCode)
		}
	}
	if strings.Contains(l.String(), "order placed") {
		t.Fatalf("an order on the deployed shop:\n%s", l.String())
	}
}
