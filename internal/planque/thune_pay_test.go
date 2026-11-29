package planque

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
)

func payServer(now *time.Time) *Server {
	return &Server{KV: &store.Memory{}, Now: func() time.Time { return *now }}
}

func testAssignment() Assignment {
	return Assignment{
		Lease:    Lease{Tenant: "t1", Case: "pc_1", Version: 1, Holder: "exe_1", Amount: 250, Currency: "EUR", Host: "shop.example", Digest: "sha256:abc"},
		Checkout: "https://shop.example/pay",
		CardID:   "ic_1",
	}
}

// An assignment answers once, to the first task that claims it, with a
// report token made then; a second claim, another task, a late claim and an
// unknown id all get the 410.
func TestAssignmentClaimsOnce(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	s := payServer(&now)
	id, err := s.mintAssignment(ctx, testAssignment())
	if err != nil || len(id) != 32 {
		t.Fatalf("mint: %q, %v", id, err)
	}
	a, token, err := s.claimAssignment(ctx, id, "arn:aws:ecs:task/1")
	if err != nil || token == "" || a.Lease.Amount != 250 || a.CardID != "ic_1" || a.ID != id {
		t.Fatalf("first claim: %+v, %q, %v", a, token, err)
	}
	for name, task := range map[string]string{"the same task again": "arn:aws:ecs:task/1", "another task": "arn:aws:ecs:task/2"} {
		if _, tok, err := s.claimAssignment(ctx, id, task); !errors.Is(err, ErrAssignmentGone) || tok != "" {
			t.Errorf("%s: %q, %v; want gone", name, tok, err)
		}
	}
	if _, _, err := s.claimAssignment(ctx, "0000", "arn:aws:ecs:task/1"); !errors.Is(err, ErrAssignmentGone) {
		t.Errorf("an unknown id: %v", err)
	}
	if _, _, err := s.claimAssignment(ctx, id, ""); !errors.Is(err, ErrAssignmentGone) {
		t.Errorf("no task: %v", err)
	}
}

// An assignment no task claims within its life is gone.
func TestAssignmentExpires(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	s := payServer(&now)
	id, _ := s.mintAssignment(ctx, testAssignment())
	now = now.Add(assignmentLife + time.Second)
	if _, _, err := s.claimAssignment(ctx, id, "arn:aws:ecs:task/1"); !errors.Is(err, ErrAssignmentGone) {
		t.Fatalf("a late claim: %v; want gone", err)
	}
}

// The result comes back once, from the claiming task, with its token, and
// one of the four outcomes; until then the pull reads unknown.
func TestPayReportsOnce(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	s := payServer(&now)
	id, _ := s.mintAssignment(ctx, testAssignment())
	if r, err := s.payResultOf(ctx, id); err != nil || r.Outcome != "unknown" {
		t.Fatalf("before any claim: %+v, %v", r, err)
	}
	_, token, _ := s.claimAssignment(ctx, id, "arn:aws:ecs:task/1")
	ordered := PayResult{Outcome: "ordered", Last4: "4242", OrderRef: "A-1001"}
	refusals := map[string]struct {
		task, token string
		r           PayResult
		want        error
	}{
		"another task":   {"arn:aws:ecs:task/2", token, ordered, ErrAssignmentGone},
		"a wrong token":  {"arn:aws:ecs:task/1", strings.Repeat("0", 64), ordered, ErrReportToken},
		"no token":       {"arn:aws:ecs:task/1", "", ordered, ErrReportToken},
		"an odd outcome": {"arn:aws:ecs:task/1", token, PayResult{Outcome: "paid"}, ErrPayOutcome},
	}
	for name, c := range refusals {
		if err := s.reportPay(ctx, id, c.task, c.token, c.r); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if r, _ := s.payResultOf(ctx, id); r.Outcome != "unknown" {
		t.Fatalf("after refused reports: %+v; want unknown", r)
	}
	if err := s.reportPay(ctx, id, "arn:aws:ecs:task/1", token, ordered); err != nil {
		t.Fatalf("the report: %v", err)
	}
	if err := s.reportPay(ctx, id, "arn:aws:ecs:task/1", token, PayResult{Outcome: "not_ordered"}); !errors.Is(err, ErrAssignmentGone) {
		t.Errorf("a second report: %v; want gone", err)
	}
	if r, _ := s.payResultOf(ctx, id); r != ordered {
		t.Fatalf("the pull: %+v; want %+v", r, ordered)
	}
	// A reported assignment can't be claimed again.
	if _, _, err := s.claimAssignment(ctx, id, "arn:aws:ecs:task/3"); !errors.Is(err, ErrAssignmentGone) {
		t.Errorf("a claim after the report: %v", err)
	}
}
