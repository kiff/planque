package browserscale

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/store"
)

// fakeECS keeps every call, and answers ListTasks and DescribeTasks with
// tasks at the addresses given.
type fakeECS struct {
	calls []call
	tasks map[string]string // address → task ARN
	fail  bool
	// DescribeServices's answer
	desired, running int
}

type call struct {
	action string
	in     map[string]any
}

func (f *fakeECS) Do(_ context.Context, action string, in, out any) error {
	b, _ := json.Marshal(in)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	f.calls = append(f.calls, call{action, m})
	if f.fail {
		return errors.New("ecs down")
	}
	switch action {
	case "ListTasks":
		var arns []string
		for _, arn := range f.tasks {
			arns = append(arns, arn)
		}
		slices.Sort(arns)
		b, _ = json.Marshal(map[string]any{"taskArns": arns})
	case "DescribeTasks":
		var tasks []any
		for addr, arn := range f.tasks {
			tasks = append(tasks, map[string]any{"taskArn": arn, "lastStatus": "RUNNING", "attachments": []any{
				map[string]any{"type": "ElasticNetworkInterface", "details": []any{map[string]any{"name": "privateIPv4Address", "value": addr}}}}})
		}
		b, _ = json.Marshal(map[string]any{"tasks": tasks})
	case "DescribeServices":
		b, _ = json.Marshal(map[string]any{"services": []any{map[string]any{"desiredCount": f.desired, "runningCount": f.running}}})
	default:
		return nil
	}
	return json.Unmarshal(b, out)
}

func (f *fakeECS) actions() []string {
	var out []string
	for _, c := range f.calls {
		out = append(out, c.action)
	}
	return out
}

var now = time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)

func setter(t *testing.T) (*Setter, *fakeECS, *store.Memory) {
	t.Helper()
	f := &fakeECS{tasks: map[string]string{"10.0.1.7": "arn:aws:ecs:eu-west-1:1:task/w/aaa", "10.0.2.9": "arn:aws:ecs:eu-west-1:1:task/w/bbb"}}
	m := &store.Memory{}
	return &Setter{ECS: f, Records: m, Cluster: "w", Service: "worker", Min: 1, Max: 10, Now: func() time.Time { return now }}, f, m
}

func holds(t *testing.T, m *store.Memory, addr string, until time.Time) {
	t.Helper()
	doc, _ := json.Marshal(Record{Holder: "h1"})
	if err := m.Put(context.Background(), store.Item{PK: PK, SK: addr, Doc: doc, Lease: until.UnixMilli()}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
}

// Whatever count planque asks for, the setter sets one between its own
// minimum and maximum, and UpdateService names the count alone: never a
// task definition, a network or anything else.
func TestTheCountIsClampedAndSentAlone(t *testing.T) {
	s, f, _ := setter(t)
	for _, c := range []struct{ asked, set int }{{4, 4}, {50, 10}, {11, 10}, {0, 1}, {-3, 1}, {1, 1}, {10, 10}} {
		f.calls = nil
		got, err := s.SetCount(context.Background(), c.asked)
		if err != nil || got != c.set {
			t.Fatalf("asked %d: set %d %v, want %d", c.asked, got, err, c.set)
		}
		if len(f.calls) != 1 || f.calls[0].action != "UpdateService" {
			t.Fatalf("asked %d: %v", c.asked, f.actions())
		}
		in := f.calls[0].in
		keys := []string{}
		for k := range in {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if !slices.Equal(keys, []string{"cluster", "desiredCount", "service"}) || in["desiredCount"] != float64(c.set) || in["service"] != "worker" || in["cluster"] != "w" {
			t.Fatalf("asked %d: UpdateService sent %v", c.asked, in)
		}
	}
	// Settings that can't hold a count are refused before ECS.
	for _, bad := range []struct {
		cluster, service string
		lo, hi           int
	}{{"w", "worker", 5, 2}, {"w", "worker", -1, 2}, {"w", "worker", 0, 0}, {"", "worker", 1, 2}, {"w", "", 1, 2}} {
		f.calls = nil
		b := &Setter{ECS: f, Records: s.Records, Cluster: bad.cluster, Service: bad.service, Min: bad.lo, Max: bad.hi}
		if _, err := b.SetCount(context.Background(), 3); err == nil || len(f.calls) != 0 {
			t.Fatalf("%+v: %v %v", bad, err, f.actions())
		}
	}
}

// A task is protected only while planque's record says a live session
// holds it: on only, for the session's lease rounded up to a minute, and
// never past ten minutes.
func TestATaskIsProtectedOnlyWhileASessionHoldsIt(t *testing.T) {
	ctx := context.Background()
	s, f, m := setter(t)
	// No record, a lapsed one, a record with no holder: refused, and ECS is never asked to protect.
	if _, err := s.Protect(ctx, "10.0.1.7"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("no record: %v", err)
	}
	holds(t, m, "10.0.2.9", now.Add(-time.Second))
	if _, err := s.Protect(ctx, "10.0.2.9"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("a lapsed record: %v", err)
	}
	_ = m.Put(ctx, store.Item{PK: PK, SK: "10.0.1.8", Doc: []byte(`{}`), Lease: now.Add(time.Minute).UnixMilli()}, store.Cond{})
	if _, err := s.Protect(ctx, "10.0.1.8"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("no holder: %v", err)
	}
	for _, bad := range []string{"", "worker.local", "10.0.1.7:8080", "arn:aws:ecs:eu-west-1:1:task/w/aaa"} {
		if _, err := s.Protect(ctx, bad); err == nil {
			t.Fatalf("%q: protected", bad)
		}
	}
	if slices.Contains(f.actions(), "UpdateTaskProtection") {
		t.Fatalf("protection asked with no live session: %v", f.actions())
	}

	for _, c := range []struct {
		left time.Duration
		want int
	}{{3*time.Minute + 30*time.Second, 4}, {10 * time.Second, 1}, {10 * time.Minute, 10}, {30 * time.Minute, 10}, {24 * time.Hour, 10}} {
		f.calls = nil
		holds(t, m, "10.0.1.7", now.Add(c.left))
		d, err := s.Protect(ctx, "10.0.1.7")
		if err != nil || d != time.Duration(c.want)*time.Minute {
			t.Fatalf("%v left: %v %v", c.left, d, err)
		}
		last := f.calls[len(f.calls)-1]
		if last.action != "UpdateTaskProtection" || last.in["protectionEnabled"] != true || last.in["expiresInMinutes"] != float64(c.want) ||
			!slices.Equal(last.in["tasks"].([]any), []any{"arn:aws:ecs:eu-west-1:1:task/w/aaa"}) || len(last.in) != 4 {
			t.Fatalf("%v left: sent %v", c.left, last.in)
		}
	}
	// A live record for an address no running task has: nothing protected.
	f.calls = nil
	holds(t, m, "10.0.3.3", now.Add(time.Minute))
	if _, err := s.Protect(ctx, "10.0.3.3"); !errors.Is(err, ErrNoSession) || slices.Contains(f.actions(), "UpdateTaskProtection") {
		t.Fatalf("an address with no task: %v %v", err, f.actions())
	}
	// Protection is never sent off, by any path.
	for _, c := range f.calls {
		if c.action == "UpdateTaskProtection" && c.in["protectionEnabled"] != true {
			t.Fatalf("protection off: %v", c.in)
		}
	}
}

// The function URL takes planque's role alone; the alarm's event sets the
// minimum whatever it carries.
func TestOnlyPlanqueAndTheAlarmReachTheSetter(t *testing.T) {
	s, f, m := setter(t)
	holds(t, m, "10.0.1.7", now.Add(5*time.Minute))
	planqueRole := "planque-fn"
	h := s.Handler(
		func(r *http.Request) string { return r.Header.Get("X-Test-Caller") },
		func(arn string) bool { return RoleOf(arn) == planqueRole },
		func(r *http.Request) bool { return r.Header.Get("X-Test-Scheduled") == "1" })
	do := func(path, body, caller string, scheduled bool) (int, string) {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("X-Test-Caller", caller)
		if scheduled {
			req.Header.Set("X-Test-Scheduled", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	planque := "arn:aws:sts::123:assumed-role/planque-fn/planque-fn"
	for _, caller := range []string{"", "arn:aws:sts::123:assumed-role/browser-worker-task/abc", "arn:aws:iam::123:role/planque-fn", "arn:aws:sts::123:assumed-role/planque-fn-other/x"} {
		f.calls = nil
		if st, _ := do("/v1/count", `{"count":3}`, caller, false); st != 403 {
			t.Fatalf("count from %q: %d", caller, st)
		}
		if st, _ := do("/v1/protect", `{"task":"10.0.1.7"}`, caller, false); st != 403 || len(f.calls) != 0 {
			t.Fatalf("protect from %q: %d %v", caller, st, f.actions())
		}
	}
	if st, body := do("/v1/count", `{"count":30}`, planque, false); st != 200 || !strings.Contains(body, `"set":10`) {
		t.Fatalf("planque's count: %d %s", st, body)
	}
	for _, bad := range []string{`{}`, `{"count":"3"}`, `{"count":3,"taskDefinition":"x"}`, `not json`} {
		if st, _ := do("/v1/count", bad, planque, false); st != 400 {
			t.Fatalf("%s: %d", bad, st)
		}
	}
	if st, body := do("/v1/protect", `{"task":"10.0.1.7"}`, planque, false); st != 200 || !strings.Contains(body, `"minutes":5`) {
		t.Fatalf("planque's protect: %d %s", st, body)
	}
	if st, _ := do("/v1/protect", `{"task":"10.0.2.9"}`, planque, false); st != 409 {
		t.Fatalf("a task with no session: %d", st)
	}
	// The alarm's event, whatever it asks: within the maximum, it reads
	// and changes nothing; past it, desired or running, the minimum.
	for _, c := range []struct {
		desired, running int
		set              bool
	}{{3, 3, false}, {10, 10, false}, {0, 0, false}, {11, 4, true}, {4, 12, true}} {
		f.calls, f.desired, f.running = nil, c.desired, c.running
		st, body := do("/v1/count", `{"count":10}`, "", true)
		if st != 200 || f.calls[0].action != "DescribeServices" || f.calls[0].in["services"].([]any)[0] != "worker" {
			t.Fatalf("the alarm at %v: %d %s %v", c, st, body, f.calls)
		}
		if !c.set && (len(f.calls) != 1 || strings.Contains(body, `"set"`)) {
			t.Fatalf("the alarm within bounds changed the count: %v %s %v", c, body, f.actions())
		}
		if c.set && (len(f.calls) != 2 || f.calls[1].in["desiredCount"] != float64(1) || !strings.Contains(body, `"set":1`)) {
			t.Fatalf("the alarm past the maximum: %v %s %v", c, body, f.calls)
		}
	}
	// ECS failing is said, never a count.
	f.fail = true
	if st, _ := do("/v1/count", `{"count":3}`, planque, false); st != 502 {
		t.Fatalf("ecs down: %d", st)
	}
}

func TestRoleOf(t *testing.T) {
	for arn, want := range map[string]string{
		"arn:aws:sts::123:assumed-role/planque-fn/planque-fn": "planque-fn",
		"arn:aws:sts::123:assumed-role/planque-fn":            "",
		"arn:aws:iam::123:role/planque-fn":                    "",
		"arn:aws:sts::123:federated-user/x":                   "",
		"":                                                    "",
	} {
		if got := RoleOf(arn); got != want {
			t.Errorf("%q: %q, want %q", arn, got, want)
		}
	}
}

// planque's client reaches the setter's routes signed, and reads a task
// with no session as ErrNoSession.
func TestPlanquesClient(t *testing.T) {
	s, _, m := setter(t)
	holds(t, m, "10.0.1.7", now.Add(2*time.Minute))
	var signed []string
	h := s.Handler(func(r *http.Request) string { return "arn:aws:sts::1:assumed-role/planque-fn/s" }, func(string) bool { return true }, func(*http.Request) bool { return false })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed = append(signed, r.Header.Get("Authorization"))
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL, Region: "eu-west-1", Creds: func() (awsapi.Credentials, error) { return awsapi.Credentials{AccessKey: "AK", SecretKey: "SK"}, nil }, HTTP: srv.Client()}
	if set, err := c.Count(context.Background(), 12); err != nil || set != 10 {
		t.Fatalf("count: %d %v", set, err)
	}
	if err := c.Protect(context.Background(), "10.0.1.7"); err != nil {
		t.Fatal(err)
	}
	if err := c.Protect(context.Background(), "10.0.2.9"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("no session: %v", err)
	}
	for _, a := range signed {
		if !strings.HasPrefix(a, "AWS4-HMAC-SHA256 ") || !strings.Contains(a, "/eu-west-1/lambda/aws4_request") {
			t.Fatalf("not signed for lambda: %q", a)
		}
	}
}
