// Package browsersetter is the hosted browser's pool setter: the one place
// that changes how many worker tasks run, and protects a task that holds a
// session from scale-in (docs/browser-scale-out.md, sections 2 and 8).
//
// planque never calls ECS itself: it may only invoke the setter, with one
// of two asks (browserpool.Ask).
//   - A count: clamped to the setter's own minimum and maximum, set by the
//     deploy, and sent as the service's desired count, with nothing else: no
//     task definition, network or other field. A bug in planque, or a stolen
//     planque credential, can ask for any count but get no more than the
//     maximum, and can't change what runs.
//   - A run whose task to protect: the setter reads that run's pool record,
//     and only if it's live does it protect the task at the record's
//     address, found among the service's own running tasks. Protection is
//     only ever set on, for at most one session's longest life (10 minutes),
//     never off: its expiry ends it.
package browsersetter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browserpool"
	"github.com/kiff/planque/internal/store"
)

// MaxMost is the highest maximum the setter takes, as the deploy's MAX_MOST:
// each raise is the owner's, with its cost, and an edit to both, reviewed.
const MaxMost = 10

// LongestProtect is the longest a task is protected for: one session's
// longest life.
const LongestProtect = 10 * time.Minute

// ECS is the ECS JSON API (awsapi.Client).
type ECS interface {
	Do(ctx context.Context, action string, in, out any) error
}

// Setter holds the service it sets and its bounds.
type Setter struct {
	ECS      ECS
	KV       store.KV
	Cluster  string
	Service  string
	Min, Max int
	Now      func() time.Time
}

func (s *Setter) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Answer is the setter's answer to planque.
type Answer struct {
	// Count is the desired count sent, after the clamp.
	Count int `json:"count,omitempty"`
	// Until is when the protection set ends.
	Until int64 `json:"until,omitempty"`
}

// errAsk: the ask isn't one the setter takes.
var errAsk = errors.New("browsersetter: an ask is one count or one run to protect, and nothing else")

// Handle answers one invocation's payload.
func (s *Setter) Handle(ctx context.Context, payload []byte) ([]byte, error) {
	if s.Cluster == "" || s.Service == "" || s.Min < 0 || s.Max < 1 || s.Min > s.Max {
		return nil, errors.New("browsersetter: its cluster, service, minimum and maximum aren't set")
	}
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	var ask browserpool.Ask
	if err := dec.Decode(&ask); err != nil || dec.More() {
		return nil, errAsk
	}
	var a Answer
	var err error
	switch {
	case ask.Count != nil && ask.Protect == "":
		a.Count, err = s.SetCount(ctx, *ask.Count)
	case ask.Count == nil && ask.Protect != "":
		var until time.Time
		until, err = s.Protect(ctx, ask.Protect)
		a.Until = until.Unix()
	default:
		return nil, errAsk
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(a)
}

// Clamp is n within [Min, Max].
func (s *Setter) Clamp(n int) int { return min(max(n, s.Min), s.Max) }

// updateService is UpdateService's request as the setter sends it: the
// desired count and the names it applies to, never another field.
type updateService struct {
	Cluster      string `json:"cluster"`
	Service      string `json:"service"`
	DesiredCount int    `json:"desiredCount"`
}

// SetCount sets the service's desired count to n, clamped.
func (s *Setter) SetCount(ctx context.Context, n int) (int, error) {
	c := s.Clamp(n)
	if err := s.ECS.Do(ctx, "UpdateService", updateService{Cluster: s.Cluster, Service: s.Service, DesiredCount: c}, nil); err != nil {
		return 0, err
	}
	return c, nil
}

type listTasks struct {
	Cluster       string `json:"cluster"`
	ServiceName   string `json:"serviceName"`
	DesiredStatus string `json:"desiredStatus"`
}

type describeTasks struct {
	Cluster string   `json:"cluster"`
	Tasks   []string `json:"tasks"`
}

type described struct {
	Tasks []struct {
		TaskArn     string `json:"taskArn"`
		Attachments []struct {
			Type    string `json:"type"`
			Details []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"details"`
		} `json:"attachments"`
	} `json:"tasks"`
}

// updateTaskProtection is UpdateTaskProtection's request as the setter
// sends it: protection is always on, for a bounded time.
type updateTaskProtection struct {
	Cluster           string   `json:"cluster"`
	Tasks             []string `json:"tasks"`
	ProtectionEnabled bool     `json:"protectionEnabled"`
	ExpiresInMinutes  int      `json:"expiresInMinutes"`
}

// ErrNoTask: no running task of the service is at the run's address.
var ErrNoTask = errors.New("browsersetter: no running task of the service is at that address")

// Protect protects the task that runs run, read from run's pool record, from
// scale-in until the record's lease ends, at most LongestProtect from now.
func (s *Setter) Protect(ctx context.Context, run string) (time.Time, error) {
	now := s.now()
	r, leaseEnd, err := browserpool.Live(ctx, s.KV, run, now)
	if err != nil {
		return time.Time{}, err
	}
	host, _, err := net.SplitHostPort(r.Addr)
	if err != nil {
		host = r.Addr
	}
	if net.ParseIP(host) == nil {
		return time.Time{}, browserpool.ErrNoSession
	}
	arn, err := s.taskAt(ctx, host)
	if err != nil {
		return time.Time{}, err
	}
	end := min(leaseEnd.Sub(now), LongestProtect)
	minutes := max(1, int(math.Ceil(end.Minutes())))
	req := updateTaskProtection{Cluster: s.Cluster, Tasks: []string{arn}, ProtectionEnabled: true, ExpiresInMinutes: minutes}
	var out struct {
		Failures []struct{ Reason string } `json:"failures"`
	}
	if err := s.ECS.Do(ctx, "UpdateTaskProtection", req, &out); err != nil {
		return time.Time{}, err
	}
	if len(out.Failures) > 0 {
		return time.Time{}, fmt.Errorf("browsersetter: the task wasn't protected: %s", out.Failures[0].Reason)
	}
	return now.Add(time.Duration(minutes) * time.Minute), nil
}

// taskAt is the ARN of the service's running task whose private address is
// host, read from the service's own task list: an address planque names can
// only ever reach one of the service's tasks.
func (s *Setter) taskAt(ctx context.Context, host string) (string, error) {
	var listed struct {
		TaskArns []string `json:"taskArns"`
	}
	if err := s.ECS.Do(ctx, "ListTasks", listTasks{Cluster: s.Cluster, ServiceName: s.Service, DesiredStatus: "RUNNING"}, &listed); err != nil {
		return "", err
	}
	for i := 0; i < len(listed.TaskArns); i += 100 {
		var out described
		if err := s.ECS.Do(ctx, "DescribeTasks", describeTasks{Cluster: s.Cluster, Tasks: listed.TaskArns[i:min(i+100, len(listed.TaskArns))]}, &out); err != nil {
			return "", err
		}
		for _, t := range out.Tasks {
			for _, a := range t.Attachments {
				if a.Type != "ElasticNetworkInterface" {
					continue
				}
				for _, d := range a.Details {
					if d.Name == "privateIPv4Address" && d.Value == host && strings.HasPrefix(t.TaskArn, "arn:") {
						return t.TaskArn, nil
					}
				}
			}
		}
	}
	return "", ErrNoTask
}
