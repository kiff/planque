package fakes

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The deployed shop serves its terms of sale and its legal notice, so the
// purchase view's seller details and withdrawal line can be drawn from a read
// of its own pages: a 30-day return window, and a seller that says it is a
// test shop KIFF runs, not a real seller, with no shop address or customer
// contact. Both are fixed text: no
// form, no link out, nothing of the request echoed, under the shop's policy.
func TestShopHandlerServesItsTermsAndLegalNotice(t *testing.T) {
	_, h := NewShopHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	for path, wants := range map[string][]string{
		"/terms": {"Terms of sale", "30 days", "test shop"},
		"/legal": {"Legal notice", "test shop that KIFF runs", "not a real seller", "no shop address or customer contact"},
	} {
		res, err := http.Get(srv.URL + path + "?x=<b>echo</b>")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Security-Policy") != shopPolicy {
			t.Fatalf("GET %s: %d, policy %q", path, res.StatusCode, res.Header.Get("Content-Security-Policy"))
		}
		page := string(body)
		for _, want := range wants {
			if !strings.Contains(page, want) {
				t.Errorf("GET %s doesn't say %q:\n%s", path, want, page)
			}
		}
		for _, never := range []string{"<form", "<input", "<script", "http://", "https://", "echo", "@"} {
			if strings.Contains(page, never) {
				t.Errorf("GET %s carries %q: a fixed page holds no form, link out, echo or address:\n%s", path, never, page)
			}
		}
	}
}
