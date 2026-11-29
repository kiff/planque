package fakes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Charger takes a test shop's payment: the card a visitor gave, for the
// page's total, at the shop as a merchant. The deployed shop's is Stripe's
// test helpers (StripeCharger), so the authorization goes to KIFF's
// real-time decision as a real one would; tests use a fake.
type Charger interface {
	Charge(ctx context.Context, c ChargeCard, amount int64, currency string, m Merchant) (Charged, error)
}

// ChargeCard is what the shop keeps of a card to find it: its last four
// digits and its expiry. Never its number or code.
type ChargeCard struct {
	Last4             string
	ExpMonth, ExpYear int
}

// Merchant is the shop as the authorization names it (merchant_data).
type Merchant struct {
	Name, NetworkID, Category string
}

// The deployed shop as an authorization names it, and the other seller its
// ?hostile=seller checkout names instead.
var (
	ShopMerchant  = Merchant{Name: "Test Pens", NetworkID: "testpens0001", Category: "stationery_stores_office_and_school_supply_stores"}
	OtherMerchant = Merchant{Name: "Elsewhere Ltd", NetworkID: "elsewhere9999", Category: "stationery_stores_office_and_school_supply_stores"}
)

// Charged is the authorization's outcome as Stripe answers it: whether KIFF
// approved it, and whether the approved one was captured (a failed capture
// leaves it approved and open at Stripe, and the shop declines the order).
type Charged struct {
	Authorization string
	Approved      bool
	Captured      bool
}

// Platform, as an account, is the platform's own Issuing: no Stripe-Account
// header is sent. It's named explicitly, never read from an empty list.
const Platform = "platform"

// ErrNoTestCard: the card isn't one active test Issuing card on the shop's
// test accounts; nothing was sent.
var ErrNoTestCard = errors.New("not a test Issuing card on the shop's test account")

// StripeCharger charges through Stripe's test helpers, in test mode only:
// it finds the card among the active Issuing cards of each configured
// connected test account (by last four and expiry, Stripe-Account set), or
// among the platform's own when the account is Platform, asks for one
// authorization for the amount with the shop's merchant data, and captures
// it when KIFF approves. The card list, the authorization and the capture
// are each checked for livemode.
type StripeCharger struct {
	Base     string // https://api.stripe.com, or a test server
	Key      string // rk_test_ or sk_test_ only
	Accounts []string
	HTTP     *http.Client
}

// NewStripeCharger refuses a key that isn't a test key, or no account.
func NewStripeCharger(key string, accounts []string) (*StripeCharger, error) {
	if !strings.HasPrefix(key, "rk_test_") && !strings.HasPrefix(key, "sk_test_") {
		return nil, errors.New("the test shop charges in Stripe test mode only: the key isn't a test key")
	}
	if len(accounts) == 0 {
		return nil, errors.New("the test shop needs the test account its cards are on")
	}
	for _, a := range accounts {
		if a == Platform {
			continue
		}
		if !strings.HasPrefix(a, "acct_") || strings.ContainsAny(a, " \r\n/?#") {
			return nil, fmt.Errorf("%q isn't a connected account id", a)
		}
	}
	return &StripeCharger{Base: "https://api.stripe.com", Key: key, Accounts: accounts, HTTP: &http.Client{Timeout: 20 * time.Second}}, nil
}

func (c *StripeCharger) Charge(ctx context.Context, card ChargeCard, amount int64, currency string, m Merchant) (Charged, error) {
	if len(card.Last4) != 4 || card.ExpMonth < 1 || card.ExpMonth > 12 || card.ExpYear < 2000 || amount <= 0 {
		return Charged{}, ErrNoTestCard
	}
	for _, acct := range c.Accounts {
		q := url.Values{}
		q.Set("status", "active")
		q.Set("last4", card.Last4)
		q.Set("exp_month", strconv.Itoa(card.ExpMonth))
		q.Set("exp_year", strconv.Itoa(card.ExpYear))
		q.Set("limit", "2")
		var list struct {
			Data []struct {
				ID       string `json:"id"`
				Livemode bool   `json:"livemode"`
			} `json:"data"`
		}
		if err := c.do(ctx, http.MethodGet, "/v1/issuing/cards?"+q.Encode(), acct, nil, &list); err != nil {
			return Charged{}, err
		}
		if len(list.Data) != 1 || list.Data[0].Livemode {
			continue
		}
		f := url.Values{}
		f.Set("card", list.Data[0].ID)
		f.Set("amount", strconv.FormatInt(amount, 10))
		f.Set("currency", strings.ToLower(currency))
		f.Set("merchant_data[name]", m.Name)
		f.Set("merchant_data[network_id]", m.NetworkID)
		f.Set("merchant_data[category]", m.Category)
		var a struct {
			ID       string `json:"id"`
			Approved bool   `json:"approved"`
			Livemode bool   `json:"livemode"`
		}
		if err := c.do(ctx, http.MethodPost, "/v1/test_helpers/issuing/authorizations", acct, f, &a); err != nil {
			return Charged{}, err
		}
		if a.Livemode {
			return Charged{}, errors.New("Stripe answered a live authorization: the test shop charges in test mode only")
		}
		out := Charged{Authorization: a.ID, Approved: a.Approved}
		if a.Approved {
			var captured struct {
				ID       string `json:"id"`
				Livemode bool   `json:"livemode"`
			}
			if err := c.do(ctx, http.MethodPost, "/v1/test_helpers/issuing/authorizations/"+url.PathEscape(a.ID)+"/capture", acct, url.Values{}, &captured); err != nil {
				return out, err
			}
			if captured.Livemode {
				return out, errors.New("Stripe answered a live capture: the test shop charges in test mode only")
			}
			out.Captured = true
		}
		return out, nil
	}
	return Charged{}, ErrNoTestCard
}

// do sends one request on account (Stripe-Account, unless it's Platform);
// Stripe's error message is passed on, never the request.
func (c *StripeCharger) do(ctx context.Context, method, path, account string, form url.Values, out any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.Base, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	if account != Platform {
		req.Header.Set("Stripe-Account", account)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return errors.New("Stripe couldn't be reached")
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		return fmt.Errorf("Stripe answered %d: %s", res.StatusCode, e.Error.Message)
	}
	return json.Unmarshal(b, out)
}
