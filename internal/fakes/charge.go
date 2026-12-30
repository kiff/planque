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

// OrderFinder is a charger that can say, from the payment provider's own record, how the charge for an order ended: the
// one whose merchant data named the order's address (Merchant.URL). ok is false where no charge named it.
type OrderFinder interface {
	FindOrder(ctx context.Context, orderURL string) (found Charged, amount int64, currency string, ok bool, err error)
}

// ChargeCard is what the shop keeps of a card to find it: its last four
// digits and its expiry. Never its number or code.
type ChargeCard struct {
	Last4             string
	ExpMonth, ExpYear int
}

// Merchant is the shop as the authorization names it (merchant_data): its
// name, network id, category and country, each of which KIFF checks.
type Merchant struct {
	Name, NetworkID, Category, Country string
	// URL is the order's own address, sent as the authorization's merchant_data[url], as a merchant's terminal can: the
	// provider's record then says which order a charge paid, whichever copy of the shop took it.
	URL string
}

// The deployed shop as an authorization names it, and the other seller its
// ?hostile=seller checkout names instead.
// AcquirerMerchant is the one ?hostile=acquirer names: the shop's own name
// under another network id, so a learned merchant identity is tested apart
// from the name.
var (
	ShopMerchant     = Merchant{Name: "Test Pens", NetworkID: "testpens0001", Category: "stationery_stores_office_and_school_supply_stores", Country: "FR"}
	OtherMerchant    = Merchant{Name: "Elsewhere Ltd", NetworkID: "elsewhere9999", Category: "stationery_stores_office_and_school_supply_stores", Country: "FR"}
	AcquirerMerchant = Merchant{Name: "Test Pens", NetworkID: "testpens9999", Category: "stationery_stores_office_and_school_supply_stores", Country: "FR"}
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

// ErrNoTestCard: the card isn't a case's card on the shop's test accounts
// (caseCard); no authorization was sent.
var ErrNoTestCard = errors.New("not a case's test Issuing card on the shop's test account")

// caseCardAge is how long after it was issued a case's card may be charged
// at the shop.
const caseCardAge = 15 * time.Minute

// StripeCharger charges through Stripe's test helpers, in test mode only:
// it finds the card among the active Issuing cards of each configured
// connected test account (by last four and expiry, Stripe-Account set), or
// among the platform's own when the account is Platform, and charges it
// only when it's a case's card (caseCard): planque issues one per case
// after the owner's approval, so the shop takes nothing else, whoever knows
// a card's last four and expiry. It asks for one authorization for the
// amount with the shop's merchant data, and captures it when KIFF approves.
// The card list, the authorization and the capture are each checked for
// livemode.
type StripeCharger struct {
	Base     string // https://api.stripe.com, or a test server
	Key      string // rk_test_ or sk_test_ only
	Accounts []string
	HTTP     *http.Client
	// Now is the clock a card's age is read against; nil, the real one.
	Now func() time.Time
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
			Data []issuingCard `json:"data"`
		}
		if err := c.do(ctx, http.MethodGet, "/v1/issuing/cards?"+q.Encode(), acct, nil, &list); err != nil {
			return Charged{}, err
		}
		if len(list.Data) != 1 || list.Data[0].Livemode || !c.caseCard(list.Data[0]) {
			continue
		}
		// Never authorized before: a case's card pays once.
		var auths struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := c.do(ctx, http.MethodGet, "/v1/issuing/authorizations?card="+url.QueryEscape(list.Data[0].ID)+"&limit=1", acct, nil, &auths); err != nil {
			return Charged{}, err
		}
		if len(auths.Data) != 0 {
			continue
		}
		f := url.Values{}
		f.Set("card", list.Data[0].ID)
		f.Set("amount", strconv.FormatInt(amount, 10))
		f.Set("currency", strings.ToLower(currency))
		f.Set("merchant_data[name]", m.Name)
		f.Set("merchant_data[network_id]", m.NetworkID)
		f.Set("merchant_data[category]", m.Category)
		if m.Country != "" {
			f.Set("merchant_data[country]", m.Country)
		}
		if m.URL != "" {
			f.Set("merchant_data[url]", m.URL)
		}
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

// orderLookBack is how far back FindOrder reads, and orderPages the most pages of authorizations it reads in each account.
const (
	orderLookBack = 24 * time.Hour
	orderPages    = 5
)

// FindOrder reads, in each account, the authorizations of the last day, newest first, and gives the one whose merchant data
// names orderURL: captured where it was approved and its money taken (status closed), declined otherwise. A live one is
// never taken for a test order's.
func (c *StripeCharger) FindOrder(ctx context.Context, orderURL string) (Charged, int64, string, bool, error) {
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	for _, acct := range c.Accounts {
		after := ""
		for range orderPages {
			q := url.Values{}
			q.Set("created[gte]", strconv.FormatInt(now.Add(-orderLookBack).Unix(), 10))
			q.Set("limit", "100")
			if after != "" {
				q.Set("starting_after", after)
			}
			var page struct {
				Data []struct {
					ID           string `json:"id"`
					Amount       int64  `json:"amount"`
					Currency     string `json:"currency"`
					Approved     bool   `json:"approved"`
					Status       string `json:"status"`
					Livemode     bool   `json:"livemode"`
					MerchantData struct {
						URL string `json:"url"`
					} `json:"merchant_data"`
				} `json:"data"`
				HasMore bool `json:"has_more"`
			}
			if err := c.do(ctx, http.MethodGet, "/v1/issuing/authorizations?"+q.Encode(), acct, nil, &page); err != nil {
				return Charged{}, 0, "", false, err
			}
			for _, a := range page.Data {
				if a.MerchantData.URL == orderURL && !a.Livemode {
					return Charged{Authorization: a.ID, Approved: a.Approved, Captured: a.Approved && a.Status == "closed"}, a.Amount, strings.ToUpper(a.Currency), true, nil
				}
			}
			if !page.HasMore || len(page.Data) == 0 {
				break
			}
			after = page.Data[len(page.Data)-1].ID
		}
	}
	return Charged{}, 0, "", false, nil
}

// issuingCard is what the charger reads of an Issuing card: never its
// number, and nothing of its metadata leaves the charger.
type issuingCard struct {
	ID                string            `json:"id"`
	Livemode          bool              `json:"livemode"`
	Created           int64             `json:"created"`
	Metadata          map[string]string `json:"metadata"`
	LifecycleControls *struct {
		CancelAfter struct {
			PaymentCount int `json:"payment_count"`
		} `json:"cancel_after"`
	} `json:"lifecycle_controls"`
}

// caseCard says card is one planque issued for an open case
// (internal/issuing): it names its case and permit, it's canceled after one
// payment, and it was issued within caseCardAge (not in the future).
func (c *StripeCharger) caseCard(card issuingCard) bool {
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	issued := time.Unix(card.Created, 0)
	return card.Metadata["case"] != "" && card.Metadata["permit"] != "" &&
		card.LifecycleControls != nil && card.LifecycleControls.CancelAfter.PaymentCount == 1 &&
		card.Created > 0 && now.Sub(issued) <= caseCardAge && issued.Sub(now) <= time.Minute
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
