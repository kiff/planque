package issuing

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
)

// Setup makes a tenant's own test account and the cardholder its cards go
// to, once, by an operator (cmd/issuingsetup), with the test key: never a
// live one (New refuses it), and every answer is checked for livemode.

// TestAccount is a connected account as the setup reads it back: its id,
// whether it's live, whether card_issuing is active, and the names (never
// the values) of what Stripe still needs.
type TestAccount struct {
	ID          string   `json:"id"`
	Livemode    bool     `json:"livemode"`
	CardIssuing string   `json:"card_issuing"`
	Due         []string `json:"currently_due"`
}

// TestCardholder is a cardholder as the setup reads it back.
type TestCardholder struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Livemode bool   `json:"livemode"`
}

var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

// CreateTestAccount makes a custom connected account in country, asking for
// card_issuing, on the platform cl's key belongs to. idem keeps a retry from
// making a second one.
func (cl *Client) CreateTestAccount(ctx context.Context, country, email, idem string) (TestAccount, error) {
	if cl.Account != "" {
		return TestAccount{}, errors.New("issuing: a connected account is made on the platform, not on another account")
	}
	if !countryCode.MatchString(country) || email == "" || idem == "" {
		return TestAccount{}, errors.New("issuing: a test account needs a two-letter country, an email and an idempotency key")
	}
	f := url.Values{}
	f.Set("type", "custom")
	f.Set("country", country)
	f.Set("email", email)
	f.Set("capabilities[card_issuing][requested]", "true")
	f.Set("metadata[purpose]", "test purchases")
	var raw struct {
		ID           string            `json:"id"`
		Livemode     bool              `json:"livemode"`
		Capabilities map[string]string `json:"capabilities"`
		Requirements struct {
			CurrentlyDue []string `json:"currently_due"`
		} `json:"requirements"`
	}
	if err := cl.do(ctx, http.MethodPost, "/v1/accounts", f, idem, &raw); err != nil {
		return TestAccount{}, err
	}
	if raw.Livemode {
		return TestAccount{}, ErrLiveKey
	}
	if !accountID.MatchString(raw.ID) {
		return TestAccount{}, errors.New("issuing: Stripe's answer isn't an account")
	}
	due := slices.Clone(raw.Requirements.CurrentlyDue)
	slices.Sort(due)
	return TestAccount{ID: raw.ID, CardIssuing: raw.Capabilities["card_issuing"], Due: due}, nil
}

// TestBilling is a test cardholder's billing address.
type TestBilling struct {
	Line1, City, PostalCode, Country string
}

// CreateTestCardholder makes the cardholder a's cards go to, on account
// (Stripe-Account), as an individual named name.
func (cl *Client) CreateTestCardholder(ctx context.Context, account, name, email string, b TestBilling, idem string) (TestCardholder, error) {
	if !accountID.MatchString(account) || name == "" || email == "" || idem == "" ||
		b.Line1 == "" || b.City == "" || b.PostalCode == "" || !countryCode.MatchString(b.Country) {
		return TestCardholder{}, errors.New("issuing: a test cardholder needs its account, a name, an email, a billing address and an idempotency key")
	}
	on := *cl
	on.Account = account
	f := url.Values{}
	f.Set("type", "individual")
	f.Set("name", name)
	f.Set("email", email)
	f.Set("status", "active")
	f.Set("billing[address][line1]", b.Line1)
	f.Set("billing[address][city]", b.City)
	f.Set("billing[address][postal_code]", b.PostalCode)
	f.Set("billing[address][country]", b.Country)
	var h TestCardholder
	if err := on.do(ctx, http.MethodPost, "/v1/issuing/cardholders", f, idem, &h); err != nil {
		return TestCardholder{}, err
	}
	if h.Livemode {
		return TestCardholder{}, ErrLiveKey
	}
	if !cardholderID.MatchString(h.ID) {
		return TestCardholder{}, errors.New("issuing: Stripe's answer isn't a cardholder")
	}
	return h, nil
}
