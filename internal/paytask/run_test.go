package paytask

import (
	"context"
	"errors"
	"strings"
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
	payErr   error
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
			return r.payRes, r.payErr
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

// Why a payment ended without an order is never dropped (30 Nov, a test
// purchase: not_ordered in 200 ms, its reason gone): the step the worker
// names goes in the result's ended, and the step and its fixed sentence to
// the log, never the step's own error (a URL with its query, a command
// line, an issuer's message). An unknown outcome is logged with its own fixed
// sentence and names no step; an order logs nothing.
func TestTheTaskReportsAndLogsWhyNoOrder(t *testing.T) {
	type line struct{ outcome, class, reason string }
	run := func(res cardfill.Result, err error) (payjob.PayResult, []line) {
		r := &rig{card: ownCard(), payRes: res, payErr: err}
		var logged []line
		st := r.steps()
		st.Log = func(outcome, class, reason string) { logged = append(logged, line{outcome, class, reason}) }
		out, runErr := Run(context.Background(), st)
		if runErr != nil || len(r.reported) != 1 || r.reported[0] != out {
			t.Fatalf("run: %+v, %v, reported %v", out, runErr, r.reported)
		}
		return out, logged
	}
	capped := &browserworker.NotOrdered{Class: "case_not_fillable", Err: cardfill.ErrCardOutsideCap}
	out, logged := run(cardfill.Result{Outcome: "not_ordered"}, capped)
	if out.Ended != "case_not_fillable" || len(logged) != 1 || logged[0] != (line{"not_ordered", "case_not_fillable", browserworker.NotOrderedSentence(capped)}) {
		t.Fatalf("a capped card: %+v, logged %v", out, logged)
	}
	// A step's own words never reach the log: not the card's number, a URL's query, nor any digit run.
	leaky := &browserworker.NotOrdered{Class: "fill", Err: errors.New("field rejected 4000009990001234 at https://shop.example/pay?session=s3cr3t&cart=99887766554433")}
	out, logged = run(cardfill.Result{Outcome: "not_ordered"}, leaky)
	if out.Ended != "fill" || len(logged) != 1 || logged[0].reason != browserworker.NotOrderedSentence(leaky) {
		t.Fatalf("a step's words: %+v, logged %v", out, logged)
	}
	for _, secret := range []string{"4000009990001234", "1234", "session", "s3cr3t", "99887766554433", "shop.example"} {
		if strings.Contains(logged[0].class+" "+logged[0].reason, secret) {
			t.Errorf("the log carries %q: %v", secret, logged[0])
		}
	}
	// An error naming no step: a fixed sentence, still never its words.
	if _, logged := run(cardfill.Result{Outcome: "not_ordered"}, errors.New("https://shop.example/pay?token=abc")); len(logged) != 1 || strings.Contains(logged[0].reason, "token") || logged[0].class != "" {
		t.Fatalf("no step: logged %v", logged)
	}
	// Unknown: logged with its own sentence, no step in ended (the order may exist).
	if out, logged := run(cardfill.Result{Outcome: "unknown"}, errors.New("the order was placed at https://shop.example/thanks?order=55, but what the site did with it isn't known")); out.Ended != "" || len(logged) != 1 || logged[0] != (line{"unknown", "", unknownSentence}) {
		t.Fatalf("unknown: %+v, logged %v", out, logged)
	}
	// Ordered: nothing logged, no ended.
	if out, logged := run(cardfill.Result{Outcome: "ordered", OrderRef: "A-1"}, nil); out.Ended != "" || len(logged) != 0 {
		t.Fatalf("ordered: %+v, logged %v", out, logged)
	}
	// No Log set: it still reports the step.
	r := &rig{card: ownCard(), payRes: cardfill.Result{Outcome: "not_ordered"}, payErr: capped}
	if out, err := Run(context.Background(), r.steps()); err != nil || out.Ended != "case_not_fillable" {
		t.Fatalf("no log: %+v, %v", out, err)
	}
}
