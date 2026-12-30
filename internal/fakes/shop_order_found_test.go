package fakes

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// findingCharger is fakeCharger that keeps each charge under the order address it named, as the provider's record does,
// and reads it back; decline makes the next charge declined, and unread fails every read.
type findingCharger struct {
	fakeCharger
	mu       sync.Mutex
	byURL    map[string]Charged
	amounts  map[string]int64
	decline  bool
	unread   bool
	lookedUp []string
}

func (f *findingCharger) Charge(ctx context.Context, c ChargeCard, amount int64, currency string, m Merchant) (Charged, error) {
	got, err := f.fakeCharger.Charge(ctx, c, amount, currency, m)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.decline {
		got.Approved, got.Captured, f.decline = false, false, false
	}
	if f.byURL == nil {
		f.byURL, f.amounts = map[string]Charged{}, map[string]int64{}
	}
	if m.URL != "" {
		f.byURL[m.URL], f.amounts[m.URL] = got, amount
	}
	return got, err
}

func (f *findingCharger) FindOrder(_ context.Context, orderURL string) (Charged, int64, string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookedUp = append(f.lookedUp, orderURL)
	if f.unread {
		return Charged{}, 0, "", false, errors.New("Stripe couldn't be reached")
	}
	got, ok := f.byURL[orderURL]
	return got, f.amounts[orderURL], "EUR", ok, nil
}

// Invariant: an order's page says how its payment ended, by the payment provider's record, on any copy of the shop: a copy
// that never held the order says it's paid, with the same number and total its receipt gave, and pays nothing again; a
// declined one says so; one no charge named says that the shop has no payment for it; and where the record can't be read,
// it can't say, and never says that nothing was paid.
func TestACopyOfTheShopThatNeverHeldAnOrderSaysHowItsPaymentEnded(t *testing.T) {
	f := &findingCharger{}
	took, other := shopWith(f), shopWith(f)
	var mu sync.Mutex
	current := took
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		h := current
		mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	use := func(h http.Handler) { mu.Lock(); current = h; mu.Unlock() }
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ask := func(path string, form url.Values) (int, string, string) {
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
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("Location"), string(b)
	}
	card := url.Values{"cardnumber": {issuingTestPAN}, "exp": {"12 / 30"}, "cvc": {"123"}, "ccname": {"Test Cardholder"}}
	order := func() string {
		_, review, _ := ask("/order", typed())
		if !strings.HasPrefix(review, "/order/") {
			t.Fatalf("no review: %q", review)
		}
		return review
	}

	paid := order()
	if st, done, _ := ask(paid+"/place", card); st != http.StatusSeeOther || done != paid+"/done" {
		t.Fatalf("the pay: %d %q", st, done)
	}
	_, _, receipt := ask(paid+"/done", nil)
	number := orderNumber("iauth_" + ShopMerchant.NetworkID)
	if !strings.Contains(receipt, "Order "+number+" placed. Total 3.75 EUR") {
		t.Fatalf("the receipt: %s", receipt)
	}
	if len(f.asked) != 1 || f.asked[0].Merchant.URL != "https://"+strings.TrimPrefix(srv.URL, "http://")+paid {
		t.Fatalf("the charge didn't name its order: %+v", f.asked)
	}
	use(other)
	for _, path := range []string{paid, paid + "/done"} {
		if st, _, body := ask(path, nil); st != http.StatusOK || !strings.Contains(body, "This order was paid: order "+number+", total 3.75 EUR.") {
			t.Errorf("%s on a copy that never held it: %d %s", path, st, body)
		}
	}
	if st, _, body := ask(paid+"/place", card); st != http.StatusOK || !strings.Contains(body, "was paid") || len(f.asked) != 1 {
		t.Errorf("a second press on a copy that never held it: %d, %d charges, %s", st, len(f.asked), body)
	}

	use(took)
	declined := order()
	f.mu.Lock()
	f.decline = true
	f.mu.Unlock()
	_, _, _ = ask(declined+"/place", card)
	never := order()
	use(other)
	for path, says := range map[string]string{declined: "payment was declined", never: "This shop has no payment for this order."} {
		if st, _, body := ask(path, nil); st != http.StatusNotFound || !strings.Contains(body, says) || strings.Contains(body, "was paid") {
			t.Errorf("%s: %d %s, want %q", path, st, body, says)
		}
	}
	f.mu.Lock()
	f.unread = true
	f.mu.Unlock()
	if st, _, body := ask(paid, nil); st != http.StatusNotFound || !strings.Contains(body, "can't say whether it was paid") || strings.Contains(body, "nothing was paid") {
		t.Errorf("the record unread: %d %s", st, body)
	}
}

// shopWith is the deployed shop's pages, charging through c.
func shopWith(c Charger) http.Handler {
	s, h := NewShopHandler()
	s.Charger, s.Merchant = c, ShopMerchant
	return h
}

// The charge names its order's address to the provider, and FindOrder finds the authorization that named it, in the last
// day, past a page, on any of the shop's accounts; a live one, or one naming another order, is never taken for it.
func TestTheChargerFindsAnOrdersAuthorizationByItsAddress(t *testing.T) {
	f, c := newHelpers(t, "acct_other", "acct_test1")
	ctx := context.Background()
	m := ShopMerchant
	m.URL = "https://shop.example/order/v1"
	if _, err := c.Charge(ctx, ChargeCard{Last4: "0011", ExpMonth: 12, ExpYear: 2030}, 375, "EUR", m); err != nil {
		t.Fatal(err)
	}
	var named string
	for _, s := range f.sent {
		if s.Path == "/v1/test_helpers/issuing/authorizations" {
			named = s.Form.Get("merchant_data[url]")
		}
	}
	if named != m.URL {
		t.Fatalf("the authorization named %q", named)
	}
	f.mu.Lock()
	f.listed = []map[string]any{
		{"id": "iauth_live", "amount": 375, "currency": "eur", "approved": true, "status": "closed", "livemode": true, "merchant_data": map[string]any{"url": m.URL}},
		{"id": "iauth_else", "amount": 100, "currency": "eur", "approved": true, "status": "closed", "merchant_data": map[string]any{"url": "https://shop.example/order/v2"}},
	}
	f.listedNext = []map[string]any{{"id": "iauth_mine", "amount": 375, "currency": "eur", "approved": true, "status": "closed", "merchant_data": map[string]any{"url": m.URL}}}
	f.mu.Unlock()
	got, amount, currency, ok, err := c.FindOrder(ctx, m.URL)
	if err != nil || !ok || got.Authorization != "iauth_mine" || !got.Captured || amount != 375 || currency != "EUR" {
		t.Fatalf("found %+v %d %s %v %v", got, amount, currency, ok, err)
	}
	if _, _, _, ok, err := c.FindOrder(ctx, "https://shop.example/order/nobody"); ok || err != nil {
		t.Errorf("an order nothing named: %v %v", ok, err)
	}
	read := 0
	for _, s := range f.sent {
		if s.Method == http.MethodGet && s.Path == "/v1/issuing/authorizations" && s.Query.Get("created[gte]") != "" {
			read++
		}
	}
	if read == 0 {
		t.Error("the last day's authorizations weren't asked for")
	}
}
