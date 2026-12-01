// Package payproxy is the pay proxy's one decision: which sites a
// connection from a pay task's address may reach. A connection's source is
// a task's ENI in the pay cluster (ECS says which task, and the assignment
// it was started for); the sites are the hosts every pay task needs
// (planque's pay URL, Stripe's API), and, once that task holds its claim,
// the case's shop from planque's record. A source that isn't a running pay
// task reaches nothing.
package payproxy

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// JSONAPI is an AWS JSON API (awsapi.Client), ECS here.
type JSONAPI interface {
	Do(ctx context.Context, action string, in, out any) error
}

// Planque gives one task's sites (paytask.Planque).
type Planque interface {
	Sites(ctx context.Context, assignment, task string) ([]string, error)
}

// Which task holds an address is kept taskFor; the sites planque gives a
// task, keyed by address and task, cacheFor. An address a stopped task
// freed can't carry its case's shop to the next task: the next task is
// another key, and the address is looked up again after taskFor, shorter
// than Fargate takes to free and reuse an address.
const (
	taskFor  = 5 * time.Second
	cacheFor = 20 * time.Second
)

// Sites answers SitesFor for the pay proxy.
type Sites struct {
	ECS     JSONAPI
	Cluster string
	Planque Planque
	// Always are the hosts every running pay task reaches.
	Always []string
	Now    func() time.Time

	mu    sync.Mutex
	tasks map[netip.Addr]heldBy
	known map[heldBy][]cachedSites
}

// heldBy is the task at an address, when ECS said so.
type heldBy struct {
	addr             netip.Addr
	task, assignment string
	at               time.Time
}

type cachedSites struct {
	sites []string
	at    time.Time
}

// ErrNotAPayTask: the source is no running task in the pay cluster.
var ErrNotAPayTask = errors.New("the source isn't a running pay task")

func (s *Sites) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// For is the sites from may reach.
func (s *Sites) For(ctx context.Context, from netip.Addr) ([]string, error) {
	now := s.now()
	s.mu.Lock()
	h, ok := s.tasks[from]
	s.mu.Unlock()
	if !ok || now.Sub(h.at) >= taskFor {
		task, assignment, err := s.taskAt(ctx, from)
		if err != nil {
			return nil, err
		}
		h = heldBy{addr: from, task: task, assignment: assignment, at: now}
		s.mu.Lock()
		if s.tasks == nil {
			s.tasks = map[netip.Addr]heldBy{}
		}
		s.tasks[from] = h
		s.mu.Unlock()
	}
	key := heldBy{addr: from, task: h.task, assignment: h.assignment}
	s.mu.Lock()
	if c, ok := s.known[key]; ok && len(c) == 1 && now.Sub(c[0].at) < cacheFor {
		s.mu.Unlock()
		return c[0].sites, nil
	}
	s.mu.Unlock()
	sites := append([]string(nil), s.Always...)
	hosts, err := s.Planque.Sites(ctx, h.assignment, h.task)
	if err != nil {
		return nil, err
	}
	for _, x := range hosts {
		if x = strings.ToLower(strings.TrimSpace(x)); x != "" {
			sites = append(sites, x)
		}
	}
	// An answer naming no shop isn't kept: before its claim, planque answers
	// a task's sites with none (the assignment isn't claimed yet), and the
	// task's first connection is that claim itself. Kept, it would stand for
	// cacheFor and refuse the shop the task reaches next (30 Nov, a test
	// purchase: the shop was refused half a second after the claim). Asked
	// again on the next connection, the shop is there once the claim is.
	if len(sites) == len(s.Always) {
		return sites, nil
	}
	s.mu.Lock()
	if s.known == nil {
		s.known = map[heldBy][]cachedSites{}
	}
	for k, c := range s.known {
		if now.Sub(c[0].at) >= cacheFor {
			delete(s.known, k)
		}
	}
	for a, t := range s.tasks {
		if now.Sub(t.at) >= cacheFor {
			delete(s.tasks, a)
		}
	}
	s.known[key] = []cachedSites{{sites: sites, at: now}}
	s.mu.Unlock()
	return sites, nil
}

type ecsTask struct {
	TaskArn     string `json:"taskArn"`
	LastStatus  string `json:"lastStatus"`
	Attachments []struct {
		Type    string `json:"type"`
		Details []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"details"`
	} `json:"attachments"`
	Overrides struct {
		ContainerOverrides []struct {
			Environment []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"environment"`
		} `json:"containerOverrides"`
	} `json:"overrides"`
}

// taskAt is the running pay task whose ENI has address from: its id (the
// task role's session name) and the assignment RunTask gave it.
func (s *Sites) taskAt(ctx context.Context, from netip.Addr) (task, assignment string, err error) {
	var list struct {
		TaskArns []string `json:"taskArns"`
	}
	if err := s.ECS.Do(ctx, "ListTasks", map[string]any{"cluster": s.Cluster, "desiredStatus": "RUNNING", "maxResults": 100}, &list); err != nil {
		return "", "", err
	}
	if len(list.TaskArns) == 0 {
		return "", "", ErrNotAPayTask
	}
	var desc struct {
		Tasks []ecsTask `json:"tasks"`
	}
	if err := s.ECS.Do(ctx, "DescribeTasks", map[string]any{"cluster": s.Cluster, "tasks": list.TaskArns}, &desc); err != nil {
		return "", "", err
	}
	for _, t := range desc.Tasks {
		if t.LastStatus != "RUNNING" || !hasAddress(t, from) {
			continue
		}
		for _, o := range t.Overrides.ContainerOverrides {
			for _, e := range o.Environment {
				if e.Name == "PAY_ASSIGNMENT" && e.Value != "" {
					i := strings.LastIndex(t.TaskArn, "/")
					return t.TaskArn[i+1:], e.Value, nil
				}
			}
		}
	}
	return "", "", ErrNotAPayTask
}

func hasAddress(t ecsTask, from netip.Addr) bool {
	for _, a := range t.Attachments {
		if a.Type != "ElasticNetworkInterface" {
			continue
		}
		for _, d := range a.Details {
			if d.Name == "privateIPv4Address" {
				if ip, err := netip.ParseAddr(d.Value); err == nil && ip == from {
					return true
				}
			}
		}
	}
	return false
}
