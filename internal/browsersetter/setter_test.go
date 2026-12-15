package browsersetter

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browserpool"
	"github.com/kiff/planque/internal/store"
)

// fakeECS records each call as its action and the request exactly as sent,
// and answers the service's tasks: arn → private address.
type fakeECS struct {
	calls []call
	tasks map[string]string
}

type call struct {
	Action string
	Body   map[string]any
}

func (f *fakeECS) Do(_ context.Context, action string, in, out any) error {
	b, _ := json.Marshal(in)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	f.calls = append(f.calls, call{action, m})
	var ans any
	switch action {
	case "ListTasks":
		var arns []string
		for arn := range f.tasks {
			arns = append(arns, arn)
		}
		slices.Sort(arns)
		ans = map[string]any{"taskArns": arns}
	case "DescribeTasks":
		var ts []any
		for _, arn := range m["tasks"].([]any) {
			ts = append(ts, map[string]any{"taskArn": arn, "attachments": []any{map[string]any{
				"type": "ElasticNetworkInterface", "details": []any{map[string]any{"name": "privateIPv4Address", "value": f.tasks[arn.(string)]}}}}})
		}
		ans = map[string]any{"tasks": ts}
	default:
		ans = map[string]any{}
	}
	if out == nil {
		return nil
	}
	b, _ = json.Marshal(ans)
	return json.Unmarshal(b, out)
}

func (f *fakeECS) sent(action string) []map[string]any {
	var out []map[string]any
	for _, c := range f.calls {
		if c.Action == action {
			out = append(out, c.Body)
		}
	}
	return out
}

func keys(m map[string]any) []string {
	var k []string
	for key := range m {
		k = append(k, key)
	}
	slices.Sort(k)
	return k
}

// now is the real clock's: the store expires records by it (TTL).
var now = time.Now().Truncate(time.Second)

const (
	arnA = "arn:aws:ecs:eu-west-1:111122223333:task/planque-browser/aaaa"
	arnB = "arn:aws:ecs:eu-west-1:111122223333:task/planque-browser/bbbb"
	run  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

func newSetter() (*Setter, *fakeECS, *store.Memory) {
	ecs := &fakeECS{tasks: map[string]string{arnA: "10.42.1.5", arnB: "10.42.2.9"}}
	kv := &store.Memory{}
	return &Setter{ECS: ecs, KV: kv, Cluster: "planque-browser", Service: "planque-browser", Min: 1, Max: 10,
		Now: func() time.Time { return now }}, ecs, kv
}

func keep(t *testing.T, kv *store.Memory, run, addr string, lease time.Time) {
	t.Helper()
	doc, _ := json.Marshal(map[string]any{"addr": addr, "protected": false})
	if err := kv.Put(context.Background(), store.Item{PK: browserpool.PK, SK: browserpool.SK(run), Doc: doc, Ver: 2,
		Lease: lease.UnixMilli(), TTL: lease.Add(time.Hour).Unix()}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
}

func handle(t *testing.T, s *Setter, ask string) (Answer, error) {
	t.Helper()
	b, err := s.Handle(context.Background(), []byte(ask))
	var a Answer
	if err == nil {
		_ = json.Unmarshal(b, &a)
	}
	return a, err
}

// A count asked above the maximum gets the maximum, one below the minimum
// the minimum: a bug or a stolen planque credential gets no more tasks than
// the setter's own settings allow.
func TestACountIsClampedToTheSettersBounds(t *testing.T) {
	for ask, want := range map[string]int{`{"count":50}`: 10, `{"count":10}`: 10, `{"count":4}`: 4, `{"count":0}`: 1, `{"count":-7}`: 1} {
		s, ecs, _ := newSetter()
		a, err := handle(t, s, ask)
		if err != nil || a.Count != want {
			t.Fatalf("%s: %+v, %v", ask, a, err)
		}
		got := ecs.sent("UpdateService")
		if len(got) != 1 || got[0]["desiredCount"] != float64(want) {
			t.Fatalf("%s: sent %v", ask, got)
		}
	}
}

// UpdateService carries the count and the names it applies to, and nothing
// else: never a task definition, a network or another field.
func TestOnlyTheCountIsSent(t *testing.T) {
	s, ecs, _ := newSetter()
	if _, err := handle(t, s, `{"count":3}`); err != nil {
		t.Fatal(err)
	}
	got := ecs.sent("UpdateService")
	if len(got) != 1 || !slices.Equal(keys(got[0]), []string{"cluster", "desiredCount", "service"}) ||
		got[0]["cluster"] != "planque-browser" || got[0]["service"] != "planque-browser" {
		t.Fatalf("sent %v", got)
	}
	if len(ecs.calls) != 1 {
		t.Fatalf("other calls: %v", ecs.calls)
	}
}

// A task holding a live session is protected, at the address its run's
// record names, for as long as the session's lease and at most 10 minutes;
// protection is only ever set on.
func TestAStartedSessionsTaskIsProtectedOnlyOnAndForAtMostTenMinutes(t *testing.T) {
	for lease, minutes := range map[time.Duration]float64{3*time.Minute + 30*time.Second: 4, 30 * time.Minute: 10, 20 * time.Second: 1} {
		s, ecs, kv := newSetter()
		keep(t, kv, run, "10.42.2.9:8787", now.Add(lease))
		a, err := handle(t, s, `{"protect":"`+run+`"}`)
		if err != nil {
			t.Fatalf("%s: %v", lease, err)
		}
		got := ecs.sent("UpdateTaskProtection")
		if len(got) != 1 || !slices.Equal(keys(got[0]), []string{"cluster", "expiresInMinutes", "protectionEnabled", "tasks"}) {
			t.Fatalf("%s: sent %v", lease, got)
		}
		if got[0]["protectionEnabled"] != true || got[0]["expiresInMinutes"] != minutes {
			t.Fatalf("%s: sent %v", lease, got[0])
		}
		if ts := got[0]["tasks"].([]any); len(ts) != 1 || ts[0] != arnB {
			t.Fatalf("%s: protected %v", lease, ts)
		}
		if a.Until != now.Add(time.Duration(minutes)*time.Minute).Unix() {
			t.Fatalf("%s: until %d", lease, a.Until)
		}
	}
}

// A task is protected only while a session of planque's is live on it: a
// run with no record, a lapsed one, or one naming no task is refused, and
// nothing is sent to protect anything.
func TestATaskWithNoLiveSessionIsNeverProtected(t *testing.T) {
	cases := map[string]func(*store.Memory){
		"no record":  func(*store.Memory) {},
		"lapsed":     func(kv *store.Memory) { keep(t, kv, run, "10.42.1.5:8787", now.Add(-time.Second)) },
		"no address": func(kv *store.Memory) { keep(t, kv, run, "", now.Add(time.Minute)) },
		"a name":     func(kv *store.Memory) { keep(t, kv, run, "evil.example:8787", now.Add(time.Minute)) },
	}
	for name, setup := range cases {
		s, ecs, kv := newSetter()
		setup(kv)
		if _, err := handle(t, s, `{"protect":"`+run+`"}`); !errors.Is(err, browserpool.ErrNoSession) {
			t.Errorf("%s: %v", name, err)
		}
		if len(ecs.sent("UpdateTaskProtection")) != 0 {
			t.Errorf("%s: protected anyway", name)
		}
	}
}

// An address that's none of the service's running tasks protects nothing.
func TestAnAddressOutsideTheServiceProtectsNothing(t *testing.T) {
	s, ecs, kv := newSetter()
	keep(t, kv, run, "10.42.3.3:8787", now.Add(time.Minute))
	if _, err := handle(t, s, `{"protect":"`+run+`"}`); !errors.Is(err, ErrNoTask) {
		t.Fatal(err)
	}
	if len(ecs.sent("UpdateTaskProtection")) != 0 {
		t.Fatal("protected anyway")
	}
	if l := ecs.sent("ListTasks"); len(l) != 1 || l[0]["serviceName"] != "planque-browser" || l[0]["desiredStatus"] != "RUNNING" {
		t.Fatalf("listed %v", l)
	}
}

// A run is named as planque makes one, never as a key of another record.
func TestARunIsOnlyARunsName(t *testing.T) {
	for _, bad := range []string{"SET", "RUN#" + run, "../" + run, strings.ToLower(run), run + "/x", "ABC", run + run + run} {
		s, ecs, kv := newSetter()
		// A live record under the very name asked: only the name's own
		// check refuses it.
		keep(t, kv, bad, "10.42.1.5:8787", now.Add(time.Minute))
		b, _ := json.Marshal(map[string]string{"protect": bad})
		if _, err := handle(t, s, string(b)); !errors.Is(err, browserpool.ErrNoSession) {
			t.Errorf("%q: %v", bad, err)
		}
		if len(ecs.calls) != 0 {
			t.Errorf("%q: called %v", bad, ecs.calls)
		}
	}
}

// An ask is one count or one run, and nothing else.
func TestAnAskIsOneThing(t *testing.T) {
	for _, bad := range []string{`{}`, `{"count":2,"protect":"` + run + `"}`, `{"count":2,"service":"other"}`,
		`{"count":2,"desiredCount":99}`, `{"count":2}{"count":9}`, `{"protect":"` + run + `","enabled":false}`, `[2]`, `2`} {
		s, ecs, kv := newSetter()
		keep(t, kv, run, "10.42.1.5:8787", now.Add(time.Minute))
		if _, err := handle(t, s, bad); err == nil {
			t.Errorf("%s: taken", bad)
		}
		if len(ecs.calls) != 0 {
			t.Errorf("%s: called %v", bad, ecs.calls)
		}
	}
}

// A setter without its settings refuses every ask.
func TestASetterWithoutItsSettingsRefuses(t *testing.T) {
	for _, mod := range []func(*Setter){
		func(s *Setter) { s.Cluster = "" }, func(s *Setter) { s.Service = "" },
		func(s *Setter) { s.Max = 0 }, func(s *Setter) { s.Min, s.Max = 5, 4 }, func(s *Setter) { s.Min = -1 },
	} {
		s, ecs, _ := newSetter()
		mod(s)
		if _, err := handle(t, s, `{"count":2}`); err == nil || len(ecs.calls) != 0 {
			t.Errorf("taken: %v %v", err, ecs.calls)
		}
	}
}
