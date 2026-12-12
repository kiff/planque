// Package browserscale is the hosted browser's task count and scale-in
// protection (docs/browser-scale-out.md §2): the setter function's own
// rules, and the client planque calls it with.
//
// planque never calls ECS itself. The setter holds the only ECS actions on
// the worker's service, and keeps its own minimum and maximum: whatever
// count it's asked for, it sets one between them, and nothing but the
// count. It protects a task from scale-in only while planque's task record
// says a session runs there, only on, and for at most one session's life.
package browserscale

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/kiff/planque/internal/store"
)

// PK is the partition of planque's task records: one item per worker task
// that runs a session, keyed by the task's address. It's the one kind of
// record the setter may read (its role's dynamodb:LeadingKeys).
const PK = "BROWSERTASK"

// MaxProtect is the longest protection the setter sets: one session's
// longest life. It's never set off; its expiry ends it.
const MaxProtect = 10 * time.Minute

// Record is a task record's document: which session holds the task. Its
// item's Lease is when that session's lease ends.
type Record struct {
	Holder string `json:"holder"`
}

// ErrNoSession is a task with no live session in planque's records: it's
// never protected.
var ErrNoSession = errors.New("no live session holds that task")

// ECS is the setter's ECS client (awsapi.Client).
type ECS interface {
	Do(ctx context.Context, action string, in, out any) error
}

// Records reads planque's task records (store.Dynamo, GetItem only).
type Records interface {
	Get(ctx context.Context, pk, sk string) (store.Item, bool, error)
}

// Setter sets the worker service's desired count and protects its busy
// tasks.
type Setter struct {
	ECS      ECS
	Records  Records
	Cluster  string // the worker's cluster
	Service  string // the worker's service
	Min, Max int
	Now      func() time.Time
	Log      *slog.Logger
}

// Clamp is n between lo and hi.
func Clamp(n, lo, hi int) int {
	return max(lo, min(n, hi))
}

func (s *Setter) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Setter) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Check says whether the setter's own settings are usable.
func (s *Setter) Check() error {
	if s.Cluster == "" || s.Service == "" || s.Min < 0 || s.Max < 1 || s.Min > s.Max {
		return errors.New("the worker's cluster and service, and 0 <= BROWSER_MIN_TASKS <= BROWSER_MAX_TASKS with a maximum of at least 1, are required")
	}
	return nil
}

// SetCount sets the service's desired count to n clamped to the setter's
// minimum and maximum, with UpdateService naming the count alone. It
// answers the count set.
func (s *Setter) SetCount(ctx context.Context, n int) (int, error) {
	if err := s.Check(); err != nil {
		return 0, err
	}
	set := Clamp(n, s.Min, s.Max)
	in := map[string]any{"cluster": s.Cluster, "service": s.Service, "desiredCount": set}
	if err := s.ECS.Do(ctx, "UpdateService", in, nil); err != nil {
		return 0, err
	}
	// Task-hours come from these lines: the count and when (§6).
	s.log().InfoContext(ctx, "browser tasks set", slog.Int("asked", n), slog.Int("set", set))
	return set, nil
}

// Watch is the alarm's check, run at each worker task's start: it reads
// the service's desired and running counts and, when either is past the
// maximum, which no count the setter sets can be, sets the minimum. A
// count within bounds is left as it is. It answers what it read, and the
// count set when it set one.
func (s *Setter) Watch(ctx context.Context) (map[string]any, error) {
	if err := s.Check(); err != nil {
		return nil, err
	}
	var out struct {
		Services []struct {
			DesiredCount int `json:"desiredCount"`
			RunningCount int `json:"runningCount"`
		} `json:"services"`
	}
	in := map[string]any{"cluster": s.Cluster, "services": []string{s.Service}}
	if err := s.ECS.Do(ctx, "DescribeServices", in, &out); err != nil {
		return nil, err
	}
	if len(out.Services) != 1 {
		return nil, errors.New("the worker's service isn't there")
	}
	d, r := out.Services[0].DesiredCount, out.Services[0].RunningCount
	res := map[string]any{"desired": d, "running": r}
	if d <= s.Max && r <= s.Max {
		return res, nil
	}
	s.log().ErrorContext(ctx, "browser tasks past the maximum", slog.Int("desired", d), slog.Int("running", r), slog.Int("max", s.Max))
	set, err := s.SetCount(ctx, s.Min)
	if err != nil {
		return nil, err
	}
	res["set"] = set
	return res, nil
}

// Protect protects the task at addr from scale-in while planque's record
// says a live session holds it: on only, for at most MaxProtect and never
// past the session's lease. It answers how long.
func (s *Setter) Protect(ctx context.Context, addr string) (time.Duration, error) {
	if err := s.Check(); err != nil {
		return 0, err
	}
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return 0, fmt.Errorf("%q isn't a task's address", addr)
	}
	it, found, err := s.Records.Get(ctx, PK, ip.String())
	if err != nil {
		return 0, err
	}
	now := s.now()
	var rec Record
	if !found || it.Lease <= now.UnixMilli() || json.Unmarshal(it.Doc, &rec) != nil || rec.Holder == "" {
		return 0, ErrNoSession
	}
	left := min(time.UnixMilli(it.Lease).Sub(now), MaxProtect)
	// ECS takes whole minutes; a part of one rounds up, never past MaxProtect.
	minutes := min(int((left+time.Minute-1)/time.Minute), int(MaxProtect/time.Minute))
	arn, err := s.taskAt(ctx, ip)
	if err != nil {
		return 0, err
	}
	in := map[string]any{"cluster": s.Cluster, "tasks": []string{arn}, "protectionEnabled": true, "expiresInMinutes": minutes}
	if err := s.ECS.Do(ctx, "UpdateTaskProtection", in, nil); err != nil {
		return 0, err
	}
	return time.Duration(minutes) * time.Minute, nil
}

// taskAt is the ARN of the worker's running task whose network interface
// has address ip.
func (s *Setter) taskAt(ctx context.Context, ip netip.Addr) (string, error) {
	var list struct {
		TaskArns []string `json:"taskArns"`
	}
	if err := s.ECS.Do(ctx, "ListTasks", map[string]any{"cluster": s.Cluster, "serviceName": s.Service, "desiredStatus": "RUNNING", "maxResults": 100}, &list); err != nil {
		return "", err
	}
	if len(list.TaskArns) == 0 {
		return "", ErrNoSession
	}
	var desc struct {
		Tasks []struct {
			TaskArn     string `json:"taskArn"`
			LastStatus  string `json:"lastStatus"`
			Attachments []struct {
				Type    string `json:"type"`
				Details []struct {
					Name  string `json:"name"`
					Value string `json:"value"`
				} `json:"details"`
			} `json:"attachments"`
		} `json:"tasks"`
	}
	if err := s.ECS.Do(ctx, "DescribeTasks", map[string]any{"cluster": s.Cluster, "tasks": list.TaskArns}, &desc); err != nil {
		return "", err
	}
	for _, t := range desc.Tasks {
		if t.LastStatus != "RUNNING" {
			continue
		}
		for _, a := range t.Attachments {
			if a.Type != "ElasticNetworkInterface" {
				continue
			}
			for _, d := range a.Details {
				if got, err := netip.ParseAddr(d.Value); d.Name == "privateIPv4Address" && err == nil && got == ip {
					return t.TaskArn, nil
				}
			}
		}
	}
	return "", ErrNoSession
}

// Handler is the setter's function URL: POST /v1/count {"count": n} and
// POST /v1/protect {"task": "<address>"}, from caller alone (allowed, the
// IAM ARN that signed the request; the URL's AWS_IAM auth already holds
// any other principal out); and the alarm's event (scheduled), which sets
// the minimum when the service is past the maximum (Watch).
func (s *Setter) Handler(caller func(*http.Request) string, allowed func(arn string) bool, scheduled func(*http.Request) bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/count", func(w http.ResponseWriter, r *http.Request) {
		if scheduled(r) {
			// The alarm's rule, at each task start: past the maximum is a
			// runaway, back to the minimum; otherwise nothing changes.
			out, err := s.Watch(r.Context())
			answer(w, out, err)
			return
		}
		if !allowed(caller(r)) {
			http.Error(w, "only planque sets the count", http.StatusForbidden)
			return
		}
		var in struct {
			Count *int `json:"count"`
		}
		if err := read(r, &in); err != nil || in.Count == nil {
			http.Error(w, "the body is {\"count\": n}", http.StatusBadRequest)
			return
		}
		set, err := s.SetCount(r.Context(), *in.Count)
		answer(w, map[string]any{"set": set}, err)
	})
	mux.HandleFunc("POST /v1/protect", func(w http.ResponseWriter, r *http.Request) {
		if !allowed(caller(r)) {
			http.Error(w, "only planque protects a task", http.StatusForbidden)
			return
		}
		var in struct {
			Task string `json:"task"`
		}
		if err := read(r, &in); err != nil || in.Task == "" {
			http.Error(w, "the body is {\"task\": \"<address>\"}", http.StatusBadRequest)
			return
		}
		d, err := s.Protect(r.Context(), in.Task)
		if errors.Is(err, ErrNoSession) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		answer(w, map[string]any{"minutes": int(d / time.Minute)}, err)
	})
	return mux
}

func read(r *http.Request, out any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	return dec.Decode(out)
}

func answer(w http.ResponseWriter, v any, err error) {
	if err != nil {
		http.Error(w, "ECS didn't take it", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// RoleOf is the IAM role an assumed-role ARN signed as:
// arn:aws:sts::<account>:assumed-role/<role>/<session> → <role>; "" for
// any other ARN.
func RoleOf(arn string) string {
	const mark = ":assumed-role/"
	i := strings.Index(arn, mark)
	if !strings.HasPrefix(arn, "arn:aws:sts::") || i < 0 {
		return ""
	}
	rest := arn[i+len(mark):]
	j := strings.Index(rest, "/")
	if j <= 0 {
		return ""
	}
	return rest[:j]
}
