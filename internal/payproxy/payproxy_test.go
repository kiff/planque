package payproxy

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeECS struct {
	tasks string
	calls int
}

func (f *fakeECS) Do(_ context.Context, action string, in, out any) error {
	f.calls++
	switch action {
	case "ListTasks":
		return json.Unmarshal([]byte(`{"taskArns":["arn:aws:ecs:eu-west-1:1:task/pay/aa11","arn:aws:ecs:eu-west-1:1:task/pay/bb22"]}`), out)
	case "DescribeTasks":
		return json.Unmarshal([]byte(f.tasks), out)
	}
	return errors.New(action)
}

type fakePlanque struct{ asked []string }

func (f *fakePlanque) Sites(_ context.Context, assignment, task string) ([]string, error) {
	f.asked = append(f.asked, assignment+"/"+task)
	if assignment == "as1" && task == "aa11" {
		return []string{"Shop.Example"}, nil
	}
	return nil, nil
}

const twoTasks = `{"tasks":[
 {"taskArn":"arn:aws:ecs:eu-west-1:1:task/pay/aa11","lastStatus":"RUNNING",
  "attachments":[{"type":"ElasticNetworkInterface","details":[{"name":"privateIPv4Address","value":"10.0.1.5"}]}],
  "overrides":{"containerOverrides":[{"environment":[{"name":"PAY_ASSIGNMENT","value":"as1"}]}]}},
 {"taskArn":"arn:aws:ecs:eu-west-1:1:task/pay/bb22","lastStatus":"RUNNING",
  "attachments":[{"type":"ElasticNetworkInterface","details":[{"name":"privateIPv4Address","value":"10.0.1.6"}]}],
  "overrides":{"containerOverrides":[{"environment":[{"name":"PAY_ASSIGNMENT","value":"as2"}]}]}}]}`

// A task gets the hosts every pay task needs, and its own case's shop once
// planque says it holds the claim; another task gets only its own; an
// address that is no pay task gets nothing.
func TestSitesBySource(t *testing.T) {
	now := time.Date(2026, 11, 29, 5, 0, 0, 0, time.UTC)
	ecs, pl := &fakeECS{tasks: twoTasks}, &fakePlanque{}
	s := &Sites{ECS: ecs, Cluster: "pay", Planque: pl, Always: []string{"planque.example", "api.stripe.com"}, Now: func() time.Time { return now }}
	ctx := context.Background()
	got, err := s.For(ctx, netip.MustParseAddr("10.0.1.5"))
	if err != nil || !reflect.DeepEqual(got, []string{"planque.example", "api.stripe.com", "shop.example"}) {
		t.Fatalf("the claiming task: %v %v", got, err)
	}
	got, err = s.For(ctx, netip.MustParseAddr("10.0.1.6"))
	if err != nil || !reflect.DeepEqual(got, []string{"planque.example", "api.stripe.com"}) {
		t.Errorf("the other task: %v %v", got, err)
	}
	if _, err := s.For(ctx, netip.MustParseAddr("10.0.1.7")); !errors.Is(err, ErrNotAPayTask) {
		t.Errorf("no task at that address: %v", err)
	}
	if !reflect.DeepEqual(pl.asked, []string{"as1/aa11", "as2/bb22"}) {
		t.Errorf("planque asked %v", pl.asked)
	}
	// Which task holds an address is kept taskFor; a new task at the same
	// address is another key: the earlier task's shop isn't carried over.
	calls := ecs.calls
	_, _ = s.For(ctx, netip.MustParseAddr("10.0.1.5"))
	if ecs.calls != calls {
		t.Error("asked ECS again within taskFor")
	}
	now = now.Add(taskFor)
	ecs.tasks = strings.Replace(strings.Replace(twoTasks, "task/pay/aa11", "task/pay/cc33", 1), `"as1"`, `"as3"`, 1)
	got, err = s.For(ctx, netip.MustParseAddr("10.0.1.5"))
	if err != nil || !reflect.DeepEqual(got, []string{"planque.example", "api.stripe.com"}) {
		t.Errorf("a new task at a reused address: %v %v", got, err)
	}
	now = now.Add(cacheFor)
	ecs.tasks = `{"tasks":[]}`
	if _, err := s.For(ctx, netip.MustParseAddr("10.0.1.5")); !errors.Is(err, ErrNotAPayTask) {
		t.Errorf("a stopped task's address: %v", err)
	}
}

// claimingPlanque answers a task's sites as planque does: none until the task
// has claimed its assignment, then its case's shop.
type claimingPlanque struct {
	claimed bool
	asked   int
}

func (f *claimingPlanque) Sites(context.Context, string, string) ([]string, error) {
	f.asked++
	if !f.claimed {
		return nil, nil
	}
	return []string{"shop.example"}, nil
}

// A task's first connection is its claim, before which planque names no shop
// for it: that answer isn't kept, so the shop is there on the next connection
// once the claim is (30 Nov, a test purchase: the empty answer was kept, and
// the shop was refused half a second after the claim). Once named, the shop
// is kept for cacheFor, as before.
func TestSitesBeforeTheClaimAreAskedAgain(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pl := &claimingPlanque{}
	s := &Sites{ECS: &fakeECS{tasks: twoTasks}, Cluster: "pay", Planque: pl, Always: []string{"planque.example", "api.stripe.com"}, Now: func() time.Time { return now }}
	ctx := context.Background()
	task := netip.MustParseAddr("10.0.1.5")
	if got, err := s.For(ctx, task); err != nil || !reflect.DeepEqual(got, []string{"planque.example", "api.stripe.com"}) {
		t.Fatalf("before the claim: %v %v", got, err)
	}
	pl.claimed = true
	if got, err := s.For(ctx, task); err != nil || !reflect.DeepEqual(got, []string{"planque.example", "api.stripe.com", "shop.example"}) {
		t.Fatalf("after the claim, the shop: %v %v", got, err)
	}
	asked := pl.asked
	if _, err := s.For(ctx, task); err != nil || pl.asked != asked {
		t.Errorf("a named shop is asked again within cacheFor: %d → %d", asked, pl.asked)
	}
}
