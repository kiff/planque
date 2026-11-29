package planque

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/payjob"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

func payServer(now *time.Time) *Server {
	return &Server{KV: &store.Memory{}, Now: func() time.Time { return *now }}
}

func testAssignment() payjob.Assignment {
	return payjob.Assignment{
		Lease:    payjob.Lease{Tenant: "t1", Case: "pc_1", Version: 1, Holder: "exe_1", Amount: 250, Currency: "EUR", Host: "shop.example", Digest: "sha256:abc"},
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
	ordered := payjob.PayResult{Outcome: "ordered", Last4: "4242", OrderRef: "A-1001"}
	refusals := map[string]struct {
		task, token string
		r           payjob.PayResult
		want        error
	}{
		"another task":   {"arn:aws:ecs:task/2", token, ordered, ErrAssignmentGone},
		"a wrong token":  {"arn:aws:ecs:task/1", strings.Repeat("0", 64), ordered, ErrReportToken},
		"no token":       {"arn:aws:ecs:task/1", "", ordered, ErrReportToken},
		"an odd outcome": {"arn:aws:ecs:task/1", token, payjob.PayResult{Outcome: "paid"}, ErrPayOutcome},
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
	if err := s.reportPay(ctx, id, "arn:aws:ecs:task/1", token, payjob.PayResult{Outcome: "not_ordered"}); !errors.Is(err, ErrAssignmentGone) {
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

// fakeECS keeps the RunTask request it got, as JSON, and answers with one task.
type fakeECS struct {
	action string
	body   []byte
}

func (f *fakeECS) Do(_ context.Context, action string, in, out any) error {
	f.action = action
	f.body, _ = json.Marshal(in)
	return json.Unmarshal([]byte(`{"tasks":[{"taskArn":"arn:aws:ecs:task/1"}]}`), out)
}

// RunTask carries the assignment's id and nothing else of the payment: no
// case, card id, amount, host or token reaches ECS's API.
func TestECSRunnerSendsTheIDAlone(t *testing.T) {
	f := &fakeECS{}
	r := &ECSRunner{API: f, Cluster: "planque-pay", TaskDefinition: "planque-pay:3", Container: "pay", Subnets: []string{"subnet-1"}, SecurityGroups: []string{"sg-pay"}}
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	s := payServer(&now)
	id, _ := s.mintAssignment(ctx, testAssignment())
	if err := r.Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	if f.action != "RunTask" {
		t.Fatalf("action %q", f.action)
	}
	body := string(f.body)
	if !strings.Contains(body, `"PAY_ASSIGNMENT"`) || !strings.Contains(body, id) || !strings.Contains(body, `"assignPublicIp":"DISABLED"`) {
		t.Fatalf("the request: %s", body)
	}
	for _, never := range []string{"pc_1", "ic_1", "shop.example", "250", "EUR", "sha256:abc", "exe_1"} {
		if strings.Contains(body, never) {
			t.Errorf("RunTask carries %q: %s", never, body)
		}
	}
}

// event is a function URL request for path, signed by caller when one is
// given (an AWS_IAM URL), as the Lambda adapter receives it.
func event(path, body, caller string, headers map[string]string) lambda.Event {
	var e lambda.Event
	e.RawPath, e.Body, e.Headers = path, body, headers
	e.RequestContext.DomainName = "planque.example"
	e.RequestContext.HTTP.Method = "POST"
	e.RequestContext.Authorizer.IAM.UserARN = caller
	return e
}

const payRole = "arn:aws:iam::123456789012:role/planque-pay-task"

// The pay task's routes: no IAM caller (the public URL) is 404, a header
// claiming one gets nothing, another role is 403, and planque-pay's role
// claims once, then 410.
func TestPayRoutesServeThePayRoleOnly(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	s := payServer(&now)
	s.PayRole = payRole
	h := s.Handler()
	id, _ := s.mintAssignment(ctx, testAssignment())
	body := `{"assignment":"` + id + `"}`
	task := "arn:aws:sts::123456789012:assumed-role/planque-pay-task/0f1e2d3c"
	cases := []struct {
		name    string
		caller  string
		headers map[string]string
		want    int
	}{
		{"the public URL", "", nil, 404},
		{"a forged header", "", map[string]string{"x-amzn-iam-caller": task, "x-iam-caller": task}, 404},
		{"another role", "arn:aws:sts::123456789012:assumed-role/planque-lambda/x", nil, 403},
		{"another account", "arn:aws:sts::999999999999:assumed-role/planque-pay-task/x", nil, 403},
		{"a user, not the role", "arn:aws:iam::123456789012:user/planque-pay-task", nil, 403},
		{"the pay role", task, nil, 200},
		{"the pay role again", task, nil, 410},
	}
	for _, c := range cases {
		res, err := lambda.Serve(ctx, h, event("/thune/pay/claim", body, c.caller, c.headers))
		if err != nil || res.StatusCode != c.want {
			t.Errorf("%s: %d, %v; want %d", c.name, res.StatusCode, err, c.want)
		}
		if c.want == 200 && (!strings.Contains(res.Body, `"token"`) || !strings.Contains(res.Body, `"ic_1"`)) {
			t.Errorf("%s: the claim's answer: %s", c.name, res.Body)
		}
	}
	// With no pay role configured, the route refuses everyone.
	s.PayRole = ""
	if res, _ := lambda.Serve(ctx, s.Handler(), event("/thune/pay/claim", body, task, nil)); res.StatusCode != 403 {
		t.Errorf("no pay role: %d, want 403", res.StatusCode)
	}
}

type countRunner struct{ ids []string }

func (r *countRunner) Run(_ context.Context, id string) error { r.ids = append(r.ids, id); return nil }

// A Thune pay: on the owner's approval, KIFF's checkout equal to planque's
// read, the checkout armed, then one task started; every other pay refused
// with nothing started.
func TestPurchasePay(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	co := browser.Checkout{Total: "2.50", Currency: "EUR"}
	const u = "https://shop.example/pay"
	g := &Grant{ID: "g1", Tenant: "t1"}
	keep := func(s *Server) checkoutRecord {
		rec := checkoutRecord{Site: "shop.example", Checkout: co, ReadAt: now}
		if err := putDoc(ctx, s.KV, store.Item{PK: tenantPK(g.Tenant), SK: skCheckout(g.ID, u), Ver: 1}, rec, store.Cond{}); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	purchase := func() *purchaseArg {
		return &purchaseArg{Lease: payjob.Lease{Tenant: "t1", Case: "pc_1", Version: 1, Holder: "exe_1", Amount: 250, Currency: "EUR", Host: "shop.example"},
			Checkout: co, CardID: "ic_1"}
	}
	approved := permit.Permit{Approval: "apr_1"}

	s := payServer(&now)
	runner := &countRunner{}
	s.Pay = runner
	rec := keep(s)
	op, out := s.purchasePay(ctx, g, approved, browserArgs{URL: u, Purchase: purchase()}, rec, 1)
	if op != OpUnknown || len(runner.ids) != 1 {
		t.Fatalf("the pay: op %s, started %v, %v", op, runner.ids, out)
	}
	if r, err := s.payResultOf(ctx, runner.ids[0]); err != nil || r.Outcome != "unknown" {
		t.Fatalf("the assignment: %+v, %v", r, err)
	}
	a, _, err := s.claimAssignment(ctx, runner.ids[0], "arn:aws:sts::1:assumed-role/r/x")
	if err != nil || a.CardID != "ic_1" || a.Approved.Total != "2.50" || a.Lease.Case != "pc_1" || a.Checkout != u {
		t.Fatalf("the assignment carries %+v, %v", a, err)
	}
	// The checkout is armed: a second pay of it sends nothing.
	if op, _ := s.purchasePay(ctx, g, approved, browserArgs{URL: u, Purchase: purchase()}, rec, 1); op != OpNotSent || len(runner.ids) != 1 {
		t.Fatalf("a second pay: op %s, started %v", op, runner.ids)
	}

	refusals := map[string]func(*Server) (permit.Permit, *purchaseArg, string){
		"no approval":    func(*Server) (permit.Permit, *purchaseArg, string) { return permit.Permit{}, purchase(), u },
		"no planque-pay": func(s *Server) (permit.Permit, *purchaseArg, string) { s.Pay = nil; return approved, purchase(), u },
		"no card": func(*Server) (permit.Permit, *purchaseArg, string) {
			p := purchase()
			p.CardID = ""
			return approved, p, u
		},
		"another account": func(*Server) (permit.Permit, *purchaseArg, string) {
			p := purchase()
			p.Lease.Tenant = "t2"
			return approved, p, u
		},
		"another shop": func(*Server) (permit.Permit, *purchaseArg, string) {
			return approved, purchase(), "https://other.example/pay"
		},
		"another checkout": func(*Server) (permit.Permit, *purchaseArg, string) {
			p := purchase()
			p.Checkout.Total = "3.00"
			return approved, p, u
		},
		"no amount": func(*Server) (permit.Permit, *purchaseArg, string) {
			p := purchase()
			p.Lease.Amount = 0
			return approved, p, u
		},
	}
	for name, setup := range refusals {
		s := payServer(&now)
		r := &countRunner{}
		s.Pay = r
		rec := keep(s)
		p, pa, url := setup(s)
		if op, _ := s.purchasePay(ctx, g, p, browserArgs{URL: url, Purchase: pa}, rec, 1); op != OpNotSent || len(r.ids) != 0 {
			t.Errorf("%s: op %s, started %v; want nothing sent", name, op, r.ids)
		}
	}
}
