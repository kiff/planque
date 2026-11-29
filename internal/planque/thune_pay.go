package planque

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/cardfill"
	"github.com/kiff/planque/internal/store"
)

// A purchase's payment runs in planque-pay, one task per payment (the threat
// model's T3, kiff/work#86): planque mints an assignment, starts one task
// whose overrides carry the assignment's id alone, and the task fetches the
// rest with its own IAM identity. The assignment answers once, to the first
// task that claims it, within assignmentLife of being made; the task's result
// comes back once, with the report token minted beside it, for that case only.
// What the task pays against is KIFF's lease, carried as KIFF returned it,
// never planque's own copy of the case.

// assignmentLife is how long an assignment waits to be claimed.
const assignmentLife = 2 * time.Minute

// assignmentKept is how long an assignment's record stays after it ends,
// for the pull that reads its result.
const assignmentKept = 24 * time.Hour

func skAssignment(id string) string { return "PAYASSIGN#" + id }

// Lease is what KIFF's Lease returned for the case version, carried verbatim:
// the amount (minor units), the currency, the merchant's host and the digest
// of the approved checkout.
type Lease struct {
	Tenant   string `json:"tenant"`
	Case     string `json:"case"`
	Version  int    `json:"version"`
	Holder   string `json:"holder"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Host     string `json:"host"`
	Digest   string `json:"digest"`
}

// Assignment is one payment as the task fetches it: the lease, the checkout
// to open and the one approved, the signed delivery address, and the case's
// issued card's id (never its number: the task reads that from Stripe).
type Assignment struct {
	ID       string           `json:"id"`
	Lease    Lease            `json:"lease"`
	Checkout string           `json:"checkout"`
	Approved browser.Checkout `json:"approved"`
	Delivery cardfill.Address `json:"delivery"`
	CardID   string           `json:"card_id"`
}

// assignmentRecord is the assignment as kept: who claimed it and when, the
// report token's hash, and the result once reported.
type assignmentRecord struct {
	Assignment
	Made      time.Time  `json:"made"`
	ClaimedBy string     `json:"claimed_by,omitempty"`
	ClaimedAt time.Time  `json:"claimed_at,omitempty"`
	TokenHash string     `json:"token_hash,omitempty"`
	Result    *PayResult `json:"result,omitempty"`
}

// PayResult is what the task reports: its outcome, the last four digits of
// the card it paid with, the order reference the page gave, and why when it
// didn't order. A claim only: the case's state comes from Stripe's events.
type PayResult struct {
	Outcome  string `json:"outcome"` // ordered, not_ordered, issuer_check, unknown
	Last4    string `json:"last4,omitempty"`
	OrderRef string `json:"order_ref,omitempty"`
	Ended    string `json:"ended,omitempty"`
}

// Errors an assignment answers with. ErrAssignmentGone is the 410: unknown,
// expired, already claimed by another task, or already reported.
var (
	ErrAssignmentGone = errors.New("the payment assignment is gone: unknown, expired, claimed or reported")
	ErrReportToken    = errors.New("the report token isn't this assignment's")
	ErrPayOutcome     = errors.New("the outcome is ordered, not_ordered, issuer_check or unknown")
)

// mintAssignment keeps a new assignment for a and returns its id: the only
// value run-task's overrides carry.
func (s *Server) mintAssignment(ctx context.Context, a Assignment) (string, error) {
	id, err := randomHex(16)
	if err != nil {
		return "", err
	}
	a.ID = id
	now := s.now().UTC()
	rec := assignmentRecord{Assignment: a, Made: now}
	it := store.Item{PK: pkIssuing, SK: skAssignment(id), Ver: 1, TTL: now.Add(assignmentKept).Unix()}
	if err := putDoc(ctx, s.KV, it, rec, store.Cond{NotExists: true}); err != nil {
		return "", err
	}
	return id, nil
}

// claimAssignment gives the assignment to task, the first task that asks,
// within assignmentLife of its making, and the report token made now:
// returned this once, to that task alone, and kept only as its hash.
func (s *Server) claimAssignment(ctx context.Context, id, task string) (Assignment, string, error) {
	if id == "" || task == "" {
		return Assignment{}, "", ErrAssignmentGone
	}
	var rec assignmentRecord
	it, err := getDoc(ctx, s.KV, pkIssuing, skAssignment(id), &rec)
	if errors.Is(err, errNotFound) {
		return Assignment{}, "", ErrAssignmentGone
	} else if err != nil {
		return Assignment{}, "", err
	}
	now := s.now().UTC()
	if rec.ClaimedBy != "" || rec.Result != nil || now.After(rec.Made.Add(assignmentLife)) {
		return Assignment{}, "", ErrAssignmentGone
	}
	token, err := randomHex(32)
	if err != nil {
		return Assignment{}, "", err
	}
	rec.ClaimedBy, rec.ClaimedAt, rec.TokenHash = task, now, hashOf(token)
	ver := it.Ver
	it.Ver = ver + 1
	if err := putDoc(ctx, s.KV, it, rec, store.Cond{Ver: &ver}); err != nil {
		if errors.Is(err, store.ErrCondition) {
			return Assignment{}, "", ErrAssignmentGone
		}
		return Assignment{}, "", err
	}
	return rec.Assignment, token, nil
}

// reportPay keeps the task's result, once, from the task that claimed the
// assignment, with its report token.
func (s *Server) reportPay(ctx context.Context, id, task, token string, r PayResult) error {
	switch r.Outcome {
	case "ordered", "not_ordered", "issuer_check", "unknown":
	default:
		return ErrPayOutcome
	}
	var rec assignmentRecord
	it, err := getDoc(ctx, s.KV, pkIssuing, skAssignment(id), &rec)
	if errors.Is(err, errNotFound) {
		return ErrAssignmentGone
	} else if err != nil {
		return err
	}
	if rec.ClaimedBy == "" || rec.ClaimedBy != task || rec.Result != nil {
		return ErrAssignmentGone
	}
	if subtle.ConstantTimeCompare([]byte(hashOf(token)), []byte(rec.TokenHash)) != 1 {
		return ErrReportToken
	}
	rec.Result = &r
	ver := it.Ver
	it.Ver = ver + 1
	if err := putDoc(ctx, s.KV, it, rec, store.Cond{Ver: &ver}); err != nil {
		if errors.Is(err, store.ErrCondition) {
			return ErrAssignmentGone
		}
		return err
	}
	return nil
}

// payResultOf is the case's result as the pull reads it: the outcome the
// task reported, or unknown when none came (still running, or lost).
func (s *Server) payResultOf(ctx context.Context, id string) (PayResult, error) {
	var rec assignmentRecord
	if _, err := getDoc(ctx, s.KV, pkIssuing, skAssignment(id), &rec); errors.Is(err, errNotFound) {
		return PayResult{}, ErrAssignmentGone
	} else if err != nil {
		return PayResult{}, err
	}
	if rec.Result == nil {
		return PayResult{Outcome: "unknown"}, nil
	}
	return *rec.Result, nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// PayRunner starts the one planque-pay task for an assignment. Nil, no
// payment runs.
type PayRunner interface {
	Run(ctx context.Context, assignment string) error
}

// ECSRunner starts planque-pay's task in ECS (RunTask): Fargate, on private
// subnets, in the pay task's own security group, no public address, and one
// override only, the assignment's id (PAY_ASSIGNMENT). ECS's API and
// CloudTrail see the request, so nothing else of the payment is in it: no
// case, no card id, no token.
type ECSRunner struct {
	API            JSONAPI
	Cluster        string
	TaskDefinition string
	Container      string
	Subnets        []string
	SecurityGroups []string
}

// JSONAPI is an AWS JSON API (awsapi.Client).
type JSONAPI interface {
	Do(ctx context.Context, action string, in, out any) error
}

// runTaskRequest is RunTask's request, as the runner sends it.
type runTaskRequest struct {
	Cluster              string `json:"cluster"`
	TaskDefinition       string `json:"taskDefinition"`
	LaunchType           string `json:"launchType"`
	Count                int    `json:"count"`
	StartedBy            string `json:"startedBy"`
	NetworkConfiguration struct {
		AwsvpcConfiguration struct {
			Subnets        []string `json:"subnets"`
			SecurityGroups []string `json:"securityGroups"`
			AssignPublicIP string   `json:"assignPublicIp"`
		} `json:"awsvpcConfiguration"`
	} `json:"networkConfiguration"`
	Overrides struct {
		ContainerOverrides []containerOverride `json:"containerOverrides"`
	} `json:"overrides"`
}

type containerOverride struct {
	Name        string    `json:"name"`
	Environment []envPair `json:"environment"`
}

type envPair struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Run starts the task for assignment; an answer that started none is an error.
func (r *ECSRunner) Run(ctx context.Context, assignment string) error {
	if r == nil || r.API == nil || assignment == "" {
		return errors.New("planque-pay isn't configured")
	}
	var req runTaskRequest
	req.Cluster, req.TaskDefinition, req.LaunchType, req.Count, req.StartedBy = r.Cluster, r.TaskDefinition, "FARGATE", 1, "planque"
	req.NetworkConfiguration.AwsvpcConfiguration.Subnets = r.Subnets
	req.NetworkConfiguration.AwsvpcConfiguration.SecurityGroups = r.SecurityGroups
	req.NetworkConfiguration.AwsvpcConfiguration.AssignPublicIP = "DISABLED"
	req.Overrides.ContainerOverrides = []containerOverride{{Name: r.Container, Environment: []envPair{{Name: "PAY_ASSIGNMENT", Value: assignment}}}}
	var out struct {
		Tasks    []struct{ TaskArn string } `json:"tasks"`
		Failures []struct{ Reason string }  `json:"failures"`
	}
	if err := r.API.Do(ctx, "RunTask", req, &out); err != nil {
		return err
	}
	if len(out.Tasks) != 1 {
		why := "no task started"
		if len(out.Failures) > 0 {
			why = out.Failures[0].Reason
		}
		return errors.New("planque-pay: " + why)
	}
	return nil
}
