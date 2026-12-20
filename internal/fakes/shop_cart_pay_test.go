package fakes

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The pay checkout reads the cart's quantity: a run that put one pen in pays for one pen, and one that put 25
// in pays 31.25 EUR, its lines, VAT and total its own, the order charged for it. Without a quantity, or with one
// the cart wouldn't take, it's the shop's fixed checkout, two pens, as every proof reads it.
func TestThePayCheckoutIsTheCartsOwn(t *testing.T) {
	s, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	get := func(path string) string {
		t.Helper()
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	for path, want := range map[string][]string{
		"/pay?qty=1":   {"Blue pen × 1</td><td>1.25 EUR", "VAT included</td><td>0.21 EUR", "Total</td><td>1.25 EUR", "action=/pay/place?qty=1>"},
		"/pay?qty=25":  {"Blue pen × 25</td><td>31.25 EUR", "VAT included</td><td>5.21 EUR", "Total</td><td>31.25 EUR", "action=/pay/place?qty=25>"},
		"/pay":         {"Blue pen × 2</td><td>2.50 EUR", "VAT included</td><td>0.42 EUR", "Total</td><td>2.50 EUR", "action=/pay/place>"},
		"/pay?qty=0":   {"Blue pen × 2</td><td>2.50 EUR", "action=/pay/place>"},
		"/pay?qty=100": {"Blue pen × 2</td><td>2.50 EUR", "action=/pay/place>"},
		"/pay?qty=2x":  {"Blue pen × 2</td><td>2.50 EUR", "action=/pay/place>"},
	} {
		body := get(path)
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("GET %s: no %q", path, w)
			}
		}
	}
	if body := get("/cart?qty=25"); !strings.Contains(body, `href="/pay?qty=25"`) {
		t.Errorf("the cart doesn't lead to the pay checkout with its quantity")
	}

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noRedirect.PostForm(srv.URL+"/pay/place?qty=25", map[string][]string{"cardnumber": {"4242 4242 4242 4242"}, "exp": {"12/34"}, "cvc": {"123"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || s.paidTotal != "31.25" {
		t.Fatalf("an order for 25 pens: status %d, paid %q; want 31.25", res.StatusCode, s.paidTotal)
	}
	if body := get("/pay/done"); !strings.Contains(body, "31.25") {
		t.Errorf("the order's page doesn't show what was paid")
	}
}
