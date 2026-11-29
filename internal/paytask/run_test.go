package paytask

import (
	"context"
	"errors"
	"testing"

	"github.com/kiff/planque/internal/browserworker"
	"github.com/kiff/planque/internal/cardfill"
	"github.com/kiff/planque/internal/payjob"
)

type rig struct {
	claimErr error
	card     cardfill.Card
	cardErr  error
	payRes   cardfill.Result
	paid     int
	reported []payjob.PayResult
	job      browserworker.PayJob
	// cardAccount is the assignment's card account; account, what Card got.
	cardAccount, account string
}

func (r *rig) steps() Steps {
	return Steps{
		Claim: func(context.Context) (payjob.Assignment, string, error) {
			if r.claimErr != nil {
				return payjob.Assignment{}, "", r.claimErr
			}
			return payjob.Assignment{ID: "a1", CardID: "ic_1", CardAccount: r.cardAccount, Checkout: "https://shop.example/pay",
				Lease: payjob.Lease{Case: "pc_1", Amount: 250, Currency: "EUR", Host: "shop.example"}}, "tok", nil
		},
		Card: func(_ context.Context, _, account string) (cardfill.Card, error) {
			r.account = account
			return r.card, r.cardErr
		},
		Pay: func(_ context.Context, j browserworker.PayJob) (cardfill.Result, error) {
			r.paid++
			r.job = j
			return r.payRes, nil
		},
		Report: func(_ context.Context, tok string, p payjob.PayResult) error {
			if tok != "tok" {
				return errors.New("wrong token")
			}
			r.reported = append(r.reported, p)
			return nil
		},
		Arm: func(context.Context) error { return nil },
	}
}

func ownCard() cardfill.Card {
	return cardfill.Card{Number: "4000009990001234", Issued: &cardfill.Issued{CardID: "ic_1", CaseID: "pc_1", Cap: 250, Currency: "eur"}}
}

// No assignment: nothing paid, nothing reported.
func TestRunWithoutAnAssignment(t *testing.T) {
	r := &rig{claimErr: errors.New("410")}
	if _, err := Run(context.Background(), r.steps()); !errors.Is(err, ErrNoAssignment) || r.paid != 0 || len(r.reported) != 0 {
		t.Fatalf("err %v, paid %d, reported %v", err, r.paid, r.reported)
	}
}

// A card that can't be read, is another case's, or is live: nothing paid,
// not_ordered reported once.
func TestRunRefusesAnotherCard(t *testing.T) {
	other := ownCard()
	other.Issued.CaseID = "pc_2"
	live := ownCard()
	live.Issued.Livemode = true
	for name, r := range map[string]*rig{
		"unread":          {cardErr: errors.New("403")},
		"another case":    {card: other},
		"live":            {card: live},
		"not from Stripe": {card: cardfill.Card{Number: "4000009990001234"}},
	} {
		res, err := Run(context.Background(), r.steps())
		if err != nil || r.paid != 0 || len(r.reported) != 1 || res.Outcome != "not_ordered" {
			t.Errorf("%s: %+v, %v, paid %d, reported %v", name, res, err, r.paid, r.reported)
		}
	}
}

// The case's own card: paid once against the lease, the outcome and last four
// reported once.
func TestRunPaysOnceAndReports(t *testing.T) {
	r := &rig{card: ownCard(), payRes: cardfill.Result{Outcome: "ordered", OrderRef: "A-1001"}}
	res, err := Run(context.Background(), r.steps())
	if err != nil || r.paid != 1 || len(r.reported) != 1 {
		t.Fatalf("%+v, %v, paid %d, reported %v", res, err, r.paid, r.reported)
	}
	if res.Outcome != "ordered" || res.Last4 != "1234" || res.OrderRef != "A-1001" {
		t.Fatalf("result %+v", res)
	}
	if r.job.Case.ID != "pc_1" || r.job.Case.Amount != 250 || r.job.Merchant != "shop.example" {
		t.Fatalf("the job didn't carry the lease: %+v", r.job.Case)
	}
	odd := &rig{card: ownCard(), payRes: cardfill.Result{Outcome: "paid"}}
	if res, _ := Run(context.Background(), odd.steps()); res.Outcome != "unknown" {
		t.Errorf("an odd outcome reported as %q, want unknown", res.Outcome)
	}
}

// The card is read on the account the assignment names: the task never
// chooses one.
func TestTheTaskReadsTheCardOnItsAssignmentsAccount(t *testing.T) {
	r := &rig{cardAccount: "acct_tenant1", cardErr: errors.New("stop after the read")}
	_, _ = Run(context.Background(), r.steps())
	if r.account != "acct_tenant1" {
		t.Fatalf("the card was read on %q", r.account)
	}
}
