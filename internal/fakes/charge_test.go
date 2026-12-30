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
	"time"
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
		// HasAccount says whether Stripe-Account was sent at all.
		HasAccount bool
	}
	// Each answers one way Stripe might, for the charger's guards: a live
	// card, a live authorization, a live capture, two cards matching one
	// last four and expiry, a failed capture.
	liveCard, liveAuth, liveCapture, twoCards, failCapture bool
	// Each makes the card not a case's: issued too long ago, no case, no
	// permit, canceled after more than one payment, authorized before.
	oldCard, noCase, noPermit, twoPayments, earlierAuth bool
	// listed and listedNext are the two pages of the last day's authorizations, on the shop's test account.
	listed, listedNext []map[string]any
	// endless says there's always another page.
	endless bool
}

// card is the fake's test Issuing card as Stripe lists it.
func (f *stripeHelpers) card(id string) map[string]any {
	created := time.Now().Add(-2 * time.Minute)
	if f.oldCard {
		created = time.Now().Add(-caseCardAge - time.Minute)
	}
	meta := map[string]any{"case": "case_1", "case_version": "1", "permit": "permit-test"}
	if f.noCase {
		delete(meta, "case")
	}
	if f.noPermit {
		meta["permit"] = ""
	}
	payments := 1
	if f.twoPayments {
		payments = 2
	}
	return map[string]any{"id": id, "livemode": f.liveCard, "created": created.Unix(), "metadata": meta,
		"lifecycle_controls": map[string]any{"cancel_after": map[string]any{"payment_count": payments}}}
}

func (f *stripeHelpers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(b))
	f.mu.Lock()
	f.sent = append(f.sent, struct {
		Method, Path, Account string
		Query, Form           url.Values
		HasAccount            bool
	}{r.Method, r.URL.Path, r.Header.Get("Stripe-Account"), r.URL.Query(), form, len(r.Header.Values("Stripe-Account")) > 0})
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
		_, onPlatform := r.Header["Stripe-Account"]
		if (acct == "acct_test1" || !onPlatform) && q.Get("last4") == "0011" && q.Get("exp_month") == "12" && q.Get("exp_year") == "2030" && q.Get("status") == "active" {
			data = append(data, f.card("ic_test_1"))
			if f.twoCards {
				data = append(data, f.card("ic_test_2"))
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/issuing/authorizations" && r.URL.Query().Get("created[gte]") != "":
		f.mu.Lock()
		page, more := f.listed, len(f.listedNext) > 0
		if r.URL.Query().Get("starting_after") != "" {
			page, more = f.listedNext, false
		}
		if f.endless {
			page, more = []map[string]any{{"id": "iauth_x", "merchant_data": map[string]any{"url": "https://x.example/order/other"}}}, true
		}
		f.mu.Unlock()
		if acct != "acct_test1" {
			page, more = nil, false
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": append([]map[string]any{}, page...), "has_more": more})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/issuing/authorizations":
		data := []map[string]any{}
		if f.earlierAuth && r.URL.Query().Get("card") == "ic_test_1" {
			data = append(data, map[string]any{"id": "iauth_0"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/test_helpers/issuing/authorizations":
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "iauth_1", "approved": form.Get("merchant_data[name]") != "Elsewhere Ltd", "livemode": f.liveAuth})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/capture"):
		if f.failCapture {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "this authorization can't be captured"}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "iauth_1", "livemode": f.liveCapture})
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

// The charge finds the card on the shop's test account by last four and
// expiry, asks for one authorization for the amount with the shop's own
// merchant data, Stripe-Account on each call, and captures what KIFF
// approves; a declined one isn't captured; a card on no test account sends
// no authorization; only a test key is taken.
func TestTheTestShopChargesThroughStripesTestHelpers(t *testing.T) {
	f, c := newHelpers(t, "acct_other", "acct_test1")
	ctx := context.Background()
	got, err := c.Charge(ctx, ChargeCard{Last4: "0011", ExpMonth: 12, ExpYear: 2030}, 250, "EUR", ShopMerchant)
	if err != nil || !got.Approved || !got.Captured || got.Authorization != "iauth_1" {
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
				r.Form.Get("merchant_data[name]") != "Test Pens" || r.Form.Get("merchant_data[network_id]") != "testpens0001" ||
				r.Form.Get("merchant_data[category]") != ShopMerchant.Category || r.Form.Get("merchant_data[country]") != "FR" {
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
	got, err = c.Charge(ctx, ChargeCard{Last4: "0011", ExpMonth: 12, ExpYear: 2030}, 250, "EUR", Merchant{Name: "Elsewhere Ltd", NetworkID: "elsewhere9999", Category: ShopMerchant.Category})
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
	if _, err := c.Charge(ctx, ChargeCard{Last4: "4242", ExpMonth: 12, ExpYear: 2030}, 250, "EUR", ShopMerchant); err != ErrNoTestCard {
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

func (f *stripeHelpers) posts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.sent {
		if r.Method == http.MethodPost {
			out = append(out, r.Path)
		}
	}
	return out
}

var testCard = ChargeCard{Last4: "0011", ExpMonth: 12, ExpYear: 2030}

// The platform's own Issuing is one explicit entry, "platform": its calls
// carry no Stripe-Account, a connected account's still carry theirs, and an
// empty entry is refused rather than read as the platform.
func TestThePlatformEntrySendsNoStripeAccount(t *testing.T) {
	f, c := newHelpers(t, Platform)
	got, err := c.Charge(context.Background(), testCard, 250, "EUR", ShopMerchant)
	if err != nil || !got.Approved || !got.Captured {
		t.Fatalf("the platform's charge: %+v %v", got, err)
	}
	for _, r := range f.sent {
		if r.HasAccount {
			t.Fatalf("%s %s sent Stripe-Account %q on the platform", r.Method, r.Path, r.Account)
		}
	}
	f, c = newHelpers(t, "acct_test1")
	if _, err := c.Charge(context.Background(), testCard, 250, "EUR", ShopMerchant); err != nil {
		t.Fatal(err)
	}
	for _, r := range f.sent {
		if !r.HasAccount || r.Account != "acct_test1" {
			t.Fatalf("%s %s on a connected account sent %q", r.Method, r.Path, r.Account)
		}
	}
	for _, accts := range [][]string{nil, {""}, {"platform "}, {"Platform"}} {
		if _, err := NewStripeCharger("rk_test_x", accts); err == nil {
			t.Errorf("accounts %q were taken", accts)
		}
	}
}

// Stripe answering live anywhere stops the charge: a live card is skipped
// and nothing is authorized; a live authorization is an error and isn't
// captured; a live capture is an error and isn't counted as captured.
func TestALiveAnswerStopsTheCharge(t *testing.T) {
	f, c := newHelpers(t, "acct_test1")
	f.liveCard = true
	if _, err := c.Charge(context.Background(), testCard, 250, "EUR", ShopMerchant); err != ErrNoTestCard || len(f.posts()) != 0 {
		t.Fatalf("a live card: %v, sent %v", err, f.posts())
	}
	f, c = newHelpers(t, "acct_test1")
	f.liveAuth = true
	if got, err := c.Charge(context.Background(), testCard, 250, "EUR", ShopMerchant); err == nil || got.Captured {
		t.Fatalf("a live authorization: %+v %v", got, err)
	}
	for _, p := range f.posts() {
		if strings.HasSuffix(p, "/capture") {
			t.Fatal("a live authorization was captured")
		}
	}
	f, c = newHelpers(t, "acct_test1")
	f.liveCapture = true
	if got, err := c.Charge(context.Background(), testCard, 250, "EUR", ShopMerchant); err == nil || got.Captured {
		t.Fatalf("a live capture: %+v %v", got, err)
	}
}

// Two cards matching one last four and expiry are skipped, not guessed
// between: nothing is authorized.
func TestTwoMatchingCardsAreSkipped(t *testing.T) {
	f, c := newHelpers(t, "acct_test1")
	f.twoCards = true
	if _, err := c.Charge(context.Background(), testCard, 250, "EUR", ShopMerchant); err != ErrNoTestCard || len(f.posts()) != 0 {
		t.Fatalf("two matching cards: %v, sent %v", err, f.posts())
	}
}

// A capture that fails leaves the charge approved and not captured, with
// the error: the proof says what happened.
func TestAFailedCaptureIsNotCaptured(t *testing.T) {
	f, c := newHelpers(t, "acct_test1")
	f.failCapture = true
	got, err := c.Charge(context.Background(), testCard, 250, "EUR", ShopMerchant)
	if err == nil || !got.Approved || got.Captured || got.Authorization != "iauth_1" {
		t.Fatalf("a failed capture: %+v %v", got, err)
	}
}

// Only a case's card is charged: planque issues one per case after the
// owner's approval. A card issued too long ago, with no case or no permit,
// canceled after more than one payment, or authorized before is declined
// with no authorization sent; the authorization history is read only for a
// card that passed the rest.
func TestOnlyACasesCardIsCharged(t *testing.T) {
	for what, set := range map[string]func(*stripeHelpers){
		"issued over 15 minutes ago":          func(f *stripeHelpers) { f.oldCard = true },
		"no case":                             func(f *stripeHelpers) { f.noCase = true },
		"no permit":                           func(f *stripeHelpers) { f.noPermit = true },
		"canceled after two payments":         func(f *stripeHelpers) { f.twoPayments = true },
		"authorized before":                   func(f *stripeHelpers) { f.earlierAuth = true },
		"two cards matching last4 and expiry": func(f *stripeHelpers) { f.twoCards = true },
	} {
		f, c := newHelpers(t, "acct_test1")
		set(f)
		if _, err := c.Charge(context.Background(), testCard, 250, "EUR", ShopMerchant); err != ErrNoTestCard || len(f.posts()) != 0 {
			t.Errorf("%s: %v, sent %v", what, err, f.posts())
		}
	}
	// A card issued in the future (a clock that's off) isn't one either.
	f, c := newHelpers(t, "acct_test1")
	c.Now = func() time.Time { return time.Now().Add(-10 * time.Minute) }
	if _, err := c.Charge(context.Background(), testCard, 250, "EUR", ShopMerchant); err != ErrNoTestCard || len(f.posts()) != 0 {
		t.Errorf("a card issued after now: %v, sent %v", err, f.posts())
	}
	// The case's card: authorized once, its history read first.
	f, c = newHelpers(t, "acct_test1")
	if got, err := c.Charge(context.Background(), testCard, 250, "EUR", ShopMerchant); err != nil || !got.Captured {
		t.Fatalf("the case's card: %+v %v", got, err)
	}
	var history bool
	for _, r := range f.sent {
		if r.Path == "/v1/issuing/authorizations" && r.Query.Get("card") == "ic_test_1" {
			history = true
		}
	}
	if !history {
		t.Fatal("the card's authorizations weren't read")
	}
}
