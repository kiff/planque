package paytask

import (
	"context"
	"errors"

	"github.com/kiff/planque/internal/browserworker"
	"github.com/kiff/planque/internal/cardfill"
	"github.com/kiff/planque/internal/payjob"
)

// Steps are the task's dealings with the world, so its one run is the same
// in a test as in planque-pay.
type Steps struct {
	// Claim fetches this task's assignment with its own IAM identity, and the
	// report token made at the claim. An error ends the task: there's
	// nothing it may report on.
	Claim func(ctx context.Context) (payjob.Assignment, string, error)
	// Card reads the case's issued card from Stripe (Reveal.Card).
	Card func(ctx context.Context, id, account string) (cardfill.Card, error)
	// Pay pays the checkout once (the payment-only worker's Pay).
	Pay func(ctx context.Context, job browserworker.PayJob) (cardfill.Result, error)
	// Report sends the outcome back once, with the token.
	Report func(ctx context.Context, token string, r payjob.PayResult) error
	// Arm is planque's pay-once mark, set before the click.
	Arm func(ctx context.Context) error
}

// ErrNoAssignment: the task got no assignment, so it pays nothing and
// reports nothing.
var ErrNoAssignment = errors.New("planque-pay got no assignment: nothing was paid")

// Run is the task's one payment: claim, read the card, pay once, report.
// Nothing is paid when the card is another case's or live (FillableCase in
// Pay checks that too), and the number is dropped before Run returns.
func Run(ctx context.Context, s Steps) (payjob.PayResult, error) {
	a, token, err := s.Claim(ctx)
	if err != nil {
		return payjob.PayResult{}, ErrNoAssignment
	}
	report := func(r payjob.PayResult) (payjob.PayResult, error) {
		return r, s.Report(ctx, token, r)
	}
	card, err := s.Card(ctx, a.CardID, a.CardAccount)
	defer func() { card = cardfill.Card{} }()
	switch {
	case err != nil:
		return report(payjob.PayResult{Outcome: "not_ordered", Ended: "card_unread"})
	case card.Issued == nil || card.Issued.Livemode || card.Issued.CaseID != a.Lease.Case:
		return report(payjob.PayResult{Outcome: "not_ordered", Ended: "card_not_this_case"})
	}
	res, _ := s.Pay(ctx, browserworker.PayJob{
		Checkout: a.Checkout, Merchant: a.Lease.Host, Approved: a.Approved, Delivery: a.Delivery, Card: card,
		Case: browserworker.PayCase{ID: a.Lease.Case, Amount: a.Lease.Amount, Currency: a.Lease.Currency},
		Arm:  s.Arm,
	})
	out := payjob.PayResult{Outcome: res.Outcome, OrderRef: res.OrderRef}
	if card.Issued != nil && len(card.Number) >= 4 {
		out.Last4 = card.Number[len(card.Number)-4:]
	}
	switch out.Outcome {
	case "ordered", "not_ordered", "issuer_check", "unknown":
	default:
		out = payjob.PayResult{Outcome: "unknown"}
	}
	return report(out)
}
