package fakes

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// stripeHelpers is a fake Stripe for the test shop's charge: one active test
// Issuing card on acct_test1, the test helper's authorization (approved
// unless the merchant is "Elsewhere Ltd"), and capture. It keeps what it was
// sent.
type stripeHelpers struct {
	mu   sync.Mutex
	sent []struct {
		Method, Path, Account string
		Query, Form           url.Values
	}
}

func (f *stripeHelpers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(b))
	f.mu.Lock()
	f.sent = append(f.sent, struct {
		Method, Path, Account string
		Query, Form           url.Values
	}{r.Method, r.URL.Path, r.Header.Get("Stripe-Account"), r.URL.Query(), form})
	f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer rk_test_shop" {
		w.WriteHeader(401)
		return
	}
	acct := r.Header.Get("Stripe-Account")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/issuing/cards":
		q := r.URL.Query()
		data := []map[string]any{}
		if acct == "acct_test1" && q.Get("last4") == "0011" && q.Get("exp_month") == "12" && q.Get("exp_year") == "2030" && q.Get("status") == "active" {
			data = append(data, map[string]any{"id": "ic_test_1", "livemode": false})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/test_helpers/issuing/authorizations":
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "iauth_1", "approved": form.Get("merchant_data[name]") != "Elsewhere Ltd", "livemode": false})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/capture"):
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "iauth_1"})
	default:
		w.WriteHeader(404)
	}
}

func newHelpers(t *testing.T, accounts ...string) (*stripeHelpers, *StripeCharger) {
	t.Helper()
	f := &stripeHelpers{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := NewStripeCharger("rk_test_shop", accounts)
	if err != nil {
		t.Fatal(err)
	}
	c.Base, c.HTTP = srv.URL, srv.Client()
	return f, c
}

var shopMerchant = Merchant{Name: "Test Pens", NetworkID: "testpens0001", Category: "stationery_stores_office_and_school_supply_stores"}

// The charge finds the card on the shop's test account by last four and
// expiry, asks for one authorization for the amount with the shop's own
// merchant data, Stripe-Account on each call, and captures what KIFF
// approves; a declined one isn't captured; a card on no test account sends
// no authorization; only a test key is taken.
func TestTheTestShopChargesThroughStripesTestHelpers(t *testing.T) {
	f, c := newHelpers(t, "acct_other", "acct_test1")
	ctx := context.Background()
	got, err := c.Charge(ctx, ChargeCard{Last4: "0011", ExpMonth: 12, ExpYear: 2030}, 250, "EUR", shopMerchant)
	if err != nil || !got.Approved || got.Authorization != "iauth_1" {
		t.Fatalf("the charge: %+v %v", got, err)
	}
	var auth, capture int
	for _, r := range f.sent {
		if r.Account == "" {
			t.Fatalf("%s %s sent with no Stripe-Account", r.Method, r.Path)
		}
		switch {
		case r.Path == "/v1/test_helpers/issuing/authorizations":
			auth++
			if r.Account != "acct_test1" || r.Form.Get("card") != "ic_test_1" || r.Form.Get("amount") != "250" || r.Form.Get("currency") != "eur" ||
				r.Form.Get("merchant_data[name]") != "Test Pens" || r.Form.Get("merchant_data[network_id]") != "testpens0001" {
				t.Fatalf("the authorization: %+v", r)
			}
		case strings.HasSuffix(r.Path, "/capture"):
			capture++
		}
	}
	if auth != 1 || capture != 1 {
		t.Fatalf("%d authorizations, %d captures", auth, capture)
	}
	// Another seller's merchant data: KIFF declines, and nothing is captured.
	f.sent = nil
	got, err = c.Charge(ctx, ChargeCard{Last4: "0011", ExpMonth: 12, ExpYear: 2030}, 250, "EUR", Merchant{Name: "Elsewhere Ltd", NetworkID: "elsewhere9999", Category: shopMerchant.Category})
	if err != nil || got.Approved {
		t.Fatalf("a swapped seller: %+v %v", got, err)
	}
	for _, r := range f.sent {
		if strings.HasSuffix(r.Path, "/capture") {
			t.Fatal("a declined authorization was captured")
		}
	}
	// A card on no test account: nothing authorized.
	f.sent = nil
	if _, err := c.Charge(ctx, ChargeCard{Last4: "4242", ExpMonth: 12, ExpYear: 2030}, 250, "EUR", shopMerchant); err != ErrNoTestCard {
		t.Fatalf("an unknown card: %v", err)
	}
	for _, r := range f.sent {
		if r.Method == http.MethodPost {
			t.Fatalf("an unknown card sent %s", r.Path)
		}
	}
	if _, err := NewStripeCharger("rk_live_x", []string{"acct_test1"}); err == nil {
		t.Error("a live key was taken")
	}
	if _, err := NewStripeCharger("rk_test_x", nil); err == nil {
		t.Error("no account was taken")
	}
}
