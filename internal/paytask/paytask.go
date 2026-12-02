// Package paytask is planque-pay's one task: it claims one payment's
// assignment, reads the case's issued card from Stripe, pays the checkout once
// through the payment-only worker, reports the outcome, and exits. It's the
// only code that reads a card's number (the threat model's T3): planque's own
// code path never does, and nothing here logs, keeps or returns it.
package paytask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kiff/planque/internal/cardfill"
)

// Reveal is Stripe Issuing, read for one card's number: the task's own key,
// test mode only, held in planque-pay's secret and nowhere else.
type Reveal struct {
	Base string // https://api.stripe.com, or a test server
	Key  string
	HTTP *http.Client
}

// connectedAccount is a connected account's id, as the assignment names it.
var connectedAccount = regexp.MustCompile(`^acct_[A-Za-z0-9]{1,64}$`)

// ErrLiveKey: the task's key isn't a test key. Nothing is sent to Stripe.
var ErrLiveKey = errors.New("planque-pay reads cards in test mode only: the key isn't a test key")

// ErrLiveCard: Stripe says the card is live. Nothing is filled.
var ErrLiveCard = errors.New("the card is live: planque-pay fills test-mode cards only")

// NewReveal is a Reveal for key, refusing any key that isn't a test key.
func NewReveal(key string) (*Reveal, error) {
	if !strings.HasPrefix(key, "rk_test_") && !strings.HasPrefix(key, "sk_test_") {
		return nil, ErrLiveKey
	}
	return &Reveal{Base: "https://api.stripe.com", Key: key, HTTP: &http.Client{Timeout: 20 * time.Second}}, nil
}

// stripeIssuedCard is what the read takes from Stripe's answer.
type stripeIssuedCard struct {
	ID       string            `json:"id"`
	Number   string            `json:"number"`
	CVC      string            `json:"cvc"`
	ExpMonth int               `json:"exp_month"`
	ExpYear  int               `json:"exp_year"`
	Livemode bool              `json:"livemode"`
	Currency string            `json:"currency"`
	Metadata map[string]string `json:"metadata"`
	Controls struct {
		Limits []spendingLimit `json:"spending_limits"`
	} `json:"spending_controls"`
}

// Card reads card id with its number and CVC, and what lets
// cardfill.FillableCase check it: the case its metadata names, whether it's
// live, and the cap its spending is limited to. Errors never carry the
// number or Stripe's body.
func (r *Reveal) Card(ctx context.Context, id, account string) (cardfill.Card, error) {
	if r == nil || r.Key == "" || (!strings.HasPrefix(r.Key, "rk_test_") && !strings.HasPrefix(r.Key, "sk_test_")) {
		return cardfill.Card{}, ErrLiveKey
	}
	if id == "" || strings.ContainsAny(id, "/?#") {
		return cardfill.Card{}, errors.New("no card to read")
	}
	if account != "" && !connectedAccount.MatchString(account) {
		return cardfill.Card{}, errors.New("the card's account isn't an account id")
	}
	q := url.Values{}
	q.Add("expand[]", "number")
	q.Add("expand[]", "cvc")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.Base+"/v1/issuing/cards/"+url.PathEscape(id)+"?"+q.Encode(), nil)
	if err != nil {
		return cardfill.Card{}, err
	}
	req.SetBasicAuth(r.Key, "")
	// A card on a tenant's own test account is read there.
	if account != "" {
		req.Header.Set("Stripe-Account", account)
	}
	res, err := r.HTTP.Do(req)
	if err != nil {
		return cardfill.Card{}, errors.New("Stripe couldn't be reached to read the card")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return cardfill.Card{}, fmt.Errorf("Stripe answered %d to the card read", res.StatusCode)
	}
	var c stripeIssuedCard
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(&c); err != nil {
		return cardfill.Card{}, errors.New("Stripe's card answer couldn't be read")
	}
	if c.Livemode {
		return cardfill.Card{}, ErrLiveCard
	}
	return cardfill.Card{Number: c.Number, CVC: c.CVC, ExpMonth: c.ExpMonth, ExpYear: c.ExpYear,
		Issued: &cardfill.Issued{CardID: c.ID, CaseID: c.Metadata["case"], Livemode: c.Livemode, Cap: capOf(c.Controls.Limits), Currency: c.Currency}}, nil
}

// spendingLimit is one of a card's spending limits, as Stripe answers it.
type spendingLimit struct {
	Amount   int64  `json:"amount"`
	Interval string `json:"interval"`
	// Categories, when Stripe names any, bound the limit to those merchant
	// categories only: such a limit doesn't cap the card's other spending.
	Categories []string `json:"categories"`
}

// capOf is the amount a case's card is limited to: planque issues it with two
// limits of the case's amount, per_authorization and all_time
// (issuing.Client.CardParams), so the cap is the per_authorization amount,
// and only when every limit on the card names that same amount for one of
// those two intervals, for every category. No per_authorization limit, limits
// that disagree, any other interval, a limit bound to some categories, or a
// zero give 0, which FillableCase refuses: a card is
// never read as allowing more than its every limit does.
func capOf(limits []spendingLimit) int64 {
	var amount int64
	perAuthorization := false
	for _, l := range limits {
		if l.Interval != "per_authorization" && l.Interval != "all_time" || l.Amount <= 0 || len(l.Categories) > 0 || amount != 0 && l.Amount != amount {
			return 0
		}
		amount = l.Amount
		perAuthorization = perAuthorization || l.Interval == "per_authorization"
	}
	if !perAuthorization {
		return 0
	}
	return amount
}
