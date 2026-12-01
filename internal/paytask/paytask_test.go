package paytask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/cardfill"
	"github.com/kiff/planque/internal/issuing"
)

const testNumber = "4000009990001234"

func fakeStripe(t *testing.T, live bool, status int) (*Reveal, *int) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/issuing/cards/ic_1" || r.URL.Query()["expand[]"] == nil {
			t.Errorf("request %s", r.URL)
		}
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"card ` + testNumber + ` refused"}}`))
			return
		}
		livemode := "false"
		if live {
			livemode = "true"
		}
		_, _ = w.Write([]byte(`{"id":"ic_1","number":"` + testNumber + `","cvc":"123","exp_month":12,"exp_year":2030,"livemode":` + livemode +
			`,"currency":"eur","metadata":{"case":"pc_1","case_version":"1","permit":"jti_1"},"spending_controls":{"spending_limits":[{"amount":250,"interval":"per_authorization"},{"amount":250,"interval":"all_time"}]}}`))
	}))
	t.Cleanup(srv.Close)
	r, err := NewReveal("rk_test_abc")
	if err != nil {
		t.Fatal(err)
	}
	r.Base = srv.URL
	return r, &calls
}

// A test-mode card is read with what FillableCase checks: the case from its
// metadata, not live, its cap and currency.
func TestRevealReadsTheCase(t *testing.T) {
	r, _ := fakeStripe(t, false, 0)
	c, err := r.Card(context.Background(), "ic_1", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Number != testNumber || c.Issued == nil || c.Issued.CaseID != "pc_1" || c.Issued.Livemode || c.Issued.Cap != 250 || c.Issued.Currency != "eur" {
		t.Fatalf("read %+v, issued %+v", c, c.Issued)
	}
	if strings.Contains(c.String(), "1234") {
		t.Fatal("a printed card shows digits")
	}
}

// A live key sends nothing; a live card is refused; Stripe's refusal never
// reaches the error with the number in it.
func TestRevealRefuses(t *testing.T) {
	if _, err := NewReveal("rk_live_x"); !errors.Is(err, ErrLiveKey) {
		t.Errorf("a live key: %v", err)
	}
	if _, err := (&Reveal{Key: "sk_live_x"}).Card(context.Background(), "ic_1", ""); !errors.Is(err, ErrLiveKey) {
		t.Errorf("a live key on the read: %v", err)
	}
	live, _ := fakeStripe(t, true, 0)
	if _, err := live.Card(context.Background(), "ic_1", ""); !errors.Is(err, ErrLiveCard) {
		t.Errorf("a live card: %v", err)
	}
	refused, calls := fakeStripe(t, false, http.StatusForbidden)
	_, err := refused.Card(context.Background(), "ic_1", "")
	if err == nil || strings.Contains(err.Error(), testNumber) || strings.Contains(err.Error(), "1234") || *calls != 1 {
		t.Errorf("a refusal: %v (calls %d)", err, *calls)
	}
	if _, err := refused.Card(context.Background(), "../x", ""); err == nil {
		t.Error("an id with a path in it was read")
	}
}

// A card on a tenant's own test account is read there (Stripe-Account); a
// platform card names none; an account that isn't an account id is never
// sent.
func TestRevealReadsACardOnItsOwnAccount(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Stripe-Account"))
		_, _ = w.Write([]byte(`{"id":"ic_1","number":"` + testNumber + `","cvc":"123","exp_month":12,"exp_year":2030,"livemode":false,"currency":"eur","metadata":{"case":"pc_1"},"spending_controls":{"spending_limits":[{"amount":250,"interval":"per_authorization"},{"amount":250,"interval":"all_time"}]}}`))
	}))
	t.Cleanup(srv.Close)
	r, _ := NewReveal("rk_test_abc")
	r.Base = srv.URL
	if _, err := r.Card(context.Background(), "ic_1", "acct_tenant1"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Card(context.Background(), "ic_1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Card(context.Background(), "ic_1", "acct_x\r\nX-Evil: 1"); err == nil {
		t.Fatal("a malformed account was sent")
	}
	if len(got) != 2 || got[0] != "acct_tenant1" || got[1] != "" {
		t.Fatalf("Stripe-Account sent: %q", got)
	}
}

// A case's card is issued with two limits of the case's amount,
// per_authorization and all_time (internal/issuing): its cap is that amount.
// Limits that disagree, another interval, a zero, or none read as no cap, so
// FillableCase refuses the card (30 Nov, a test purchase: the cap was read
// only from a card with one limit, so planque's own two-limit card read as
// 0 and every issued case ended not_ordered before the shop).
func TestTheCardsCapIsWhatEveryLimitSays(t *testing.T) {
	per := func(a int64) spendingLimit { return spendingLimit{Amount: a, Interval: "per_authorization"} }
	all := func(a int64) spendingLimit { return spendingLimit{Amount: a, Interval: "all_time"} }
	for _, c := range []struct {
		name   string
		limits []spendingLimit
		want   int64
	}{
		{"planque's two limits", []spendingLimit{per(250), all(250)}, 250},
		{"the other order", []spendingLimit{all(250), per(250)}, 250},
		{"per authorization alone", []spendingLimit{per(250)}, 250},
		{"all time alone: no per authorization", []spendingLimit{all(250)}, 0},
		{"limits that disagree", []spendingLimit{per(250), all(500)}, 0},
		{"a lower all time", []spendingLimit{per(500), all(250)}, 0},
		{"a daily limit", []spendingLimit{per(250), {Amount: 250, Interval: "daily"}}, 0},
		{"no interval", []spendingLimit{{Amount: 250}}, 0},
		{"a zero", []spendingLimit{per(0), all(0)}, 0},
		{"a zero, then the amount", []spendingLimit{per(0), all(250)}, 0},
		{"a per authorization limit for some categories only", []spendingLimit{{Amount: 250, Interval: "per_authorization", Categories: []string{"bakeries"}}, all(250)}, 0},
		{"an all time limit for some categories only", []spendingLimit{per(250), {Amount: 250, Interval: "all_time", Categories: []string{"bakeries"}}}, 0},
		{"none", nil, 0},
	} {
		if got := capOf(c.limits); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// The card the pay reads is the card planque issues: Stripe's answer is built
// from issuing's own create request, so the reader's fake can't drift from
// the issuer again. That card reads as capped at the case's amount, and
// FillableCase lets it fill that case; another amount, another currency or
// another case refuse.
func TestTheIssuedCardReadsAsIssued(t *testing.T) {
	cl, err := issuing.New("rk_test_abc", "ich_test")
	if err != nil {
		t.Fatal(err)
	}
	params := cl.CardParams(issuing.Case{ID: "pc_1", Version: 1, State: "approved", MaxAmount: 250, Currency: "eur"}, "jti_1")
	var limits []map[string]any
	for i := 0; ; i++ {
		amount := params.Get(fmt.Sprintf("spending_controls[spending_limits][%d][amount]", i))
		if amount == "" {
			break
		}
		limit := map[string]any{"amount": json.Number(amount), "interval": params.Get(fmt.Sprintf("spending_controls[spending_limits][%d][interval]", i))}
		// A limit issuing scopes to some categories comes back with them, so the cap reads as Stripe would send it.
		var cats []string
		for j := 0; ; j++ {
			c := params.Get(fmt.Sprintf("spending_controls[spending_limits][%d][categories][%d]", i, j))
			if c == "" {
				break
			}
			cats = append(cats, c)
		}
		if len(cats) > 0 {
			limit["categories"] = cats
		}
		limits = append(limits, limit)
	}
	if len(limits) < 2 {
		t.Fatalf("issuing's request names %d limits", len(limits))
	}
	answer, _ := json.Marshal(map[string]any{"id": "ic_1", "number": testNumber, "cvc": "123", "exp_month": 12, "exp_year": 2030, "livemode": false,
		"currency": params.Get("currency"), "metadata": map[string]string{"case": "pc_1"}, "spending_controls": map[string]any{"spending_limits": limits}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(answer) }))
	t.Cleanup(srv.Close)
	r, _ := NewReveal("rk_test_abc")
	r.Base = srv.URL
	card, err := r.Card(context.Background(), "ic_1", "")
	if err != nil {
		t.Fatal(err)
	}
	if card.Issued == nil || card.Issued.Cap != 250 {
		t.Fatalf("the issued card reads as capped at %+v", card.Issued)
	}
	listed := func(string) bool { return true }
	if err := cardfill.FillableCase(cardfill.Test, card, cardfill.Case{ID: "pc_1", Amount: 250, Currency: "EUR", Host: "shop.example"}, listed); err != nil {
		t.Fatalf("the issued card doesn't fill its case: %v", err)
	}
	for name, c := range map[string]cardfill.Case{
		"another amount":   {ID: "pc_1", Amount: 249, Currency: "EUR", Host: "shop.example"},
		"another currency": {ID: "pc_1", Amount: 250, Currency: "USD", Host: "shop.example"},
		"another case":     {ID: "pc_2", Amount: 250, Currency: "EUR", Host: "shop.example"},
	} {
		if err := cardfill.FillableCase(cardfill.Test, card, c, listed); err == nil {
			t.Errorf("%s: filled", name)
		}
	}
}
