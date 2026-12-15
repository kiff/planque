// Package browserpool is the hosted browser's pool record, shared by planque,
// which writes it, and the setter (cmd/browsersetter), which reads it.
//
// Each hosted session running on the worker service is one record under one
// shared key (PK), lapsing with its session's lease. So the sessions running
// are the live records, read by one Query, and no count can drift: a session
// that never closes drops out of it when its lease ends.
//
// The setter reads only records under PK (its role's dynamodb:LeadingKeys),
// and only to check that a task it's asked to protect holds a live session.
package browserpool

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/kiff/planque/internal/store"
)

// PK is the pool's one key. Nothing else is kept under it.
const PK = "BROWSERPOOL"

// runPrefix starts each session's record's SK.
const runPrefix = "RUN#"

// SK is the record of the session run.
func SK(run string) string { return runPrefix + run }

// ValidRun reports whether run can name a session's record: what planque
// makes (rand.Text), never a path or another record's key.
func ValidRun(run string) bool {
	if len(run) < 16 || len(run) > 64 {
		return false
	}
	for _, c := range run {
		if !(c >= 'A' && c <= 'Z' || c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

// Run is a session's record: the address of the task it runs on, once the
// worker has started it ("10.0.1.5:8787"); empty before.
type Run struct {
	Addr string `json:"addr,omitempty"`
}

// Running counts the sessions whose records are live at now.
func Running(ctx context.Context, kv store.KV, now time.Time) (int, error) {
	items, err := kv.Query(ctx, PK, runPrefix)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, it := range items {
		if it.Lease > now.UnixMilli() {
			n++
		}
	}
	return n, nil
}

// Spare is how many idle tasks the pool keeps warm for the next starts:
// at least one, and a tenth of the sessions running.
func Spare(running int) int { return max(1, running/10) }

// Desired is the count planque asks the setter for: the sessions running,
// those waiting, and the spare. The setter clamps it to its own minimum and
// maximum.
func Desired(running, waiting int) int {
	return max(running, 0) + max(waiting, 0) + Spare(running)
}

// ErrNoSession: the record isn't there, has lapsed, or names no task.
var ErrNoSession = errors.New("browserpool: no live session")

// Live is run's record if it's live at now and names its task's address.
func Live(ctx context.Context, kv store.KV, run string, now time.Time) (Run, time.Time, error) {
	if !ValidRun(run) {
		return Run{}, time.Time{}, ErrNoSession
	}
	it, found, err := kv.Get(ctx, PK, SK(run))
	if err != nil {
		return Run{}, time.Time{}, err
	}
	if !found || it.Lease <= now.UnixMilli() {
		return Run{}, time.Time{}, ErrNoSession
	}
	var r Run
	if err := json.Unmarshal(it.Doc, &r); err != nil || r.Addr == "" || strings.ContainsAny(r.Addr, "/ ") {
		return Run{}, time.Time{}, ErrNoSession
	}
	return r, time.UnixMilli(it.Lease), nil
}

// Ask is what planque sends the setter: exactly one of a count or a run
// whose task to protect. Anything else is refused.
type Ask struct {
	Count   *int   `json:"count,omitempty"`
	Protect string `json:"protect,omitempty"`
}
