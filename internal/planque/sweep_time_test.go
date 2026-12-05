package planque

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/store"
)

// What mustn't wait for a quieter hour runs first: purchase cards and
// tokens past their case, ending grants, revoking sign-ins no live grant
// uses, and telling KIFF of sign-outs it missed.
func TestTheHourlySweepRunsWhatMustntWaitFirst(t *testing.T) {
	var ended int
	var err error
	names := phaseNames((&Server{}).sweepPhases(&ended, &err))
	want := []string{"cards", "tokens", "grants", "kept sign-ins", "sign-outs"}
	if len(names) < len(want) || strings.Join(names[:len(want)], ",") != strings.Join(want, ",") {
		t.Fatalf("phases %v; want %v first", names, want)
	}
}

// With too little of its run left, the hourly sweep starts no phase: it
// names the phases it didn't reach and answers, never killed in the middle
// of one. With time, it runs them all and names none.
func TestTheHourlySweepStopsCleanlyWhenItsRunIsOutOfTime(t *testing.T) {
	e := newEnv(t)
	var l logs
	e.s.Logger = slog.New(slog.NewTextHandler(&l, nil))
	run := func(left time.Duration) int {
		var ev lambda.Event
		ev.RawPath = "/v1/sweep"
		ev.RequestContext.DomainName = lambda.ScheduleDomain
		ev.RequestContext.HTTP.Method = "POST"
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(left))
		defer cancel()
		res, err := lambda.Serve(ctx, e.s.Handler(), ev)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	took := func() string { out := l.String(); l.mu.Lock(); l.b.Reset(); l.mu.Unlock(); return out }
	if st := run(sweepLast + sweepFloor - time.Second); st != 200 {
		t.Fatalf("out of time: %d, want 200", st)
	}
	out := took()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "sweep: out of time, the rest waits for the next run") || !strings.Contains(out, "cards") || !strings.Contains(out, "stored answers") || !strings.Contains(out, "runs_in_a_row=1") {
		t.Fatalf("out of time, the log says: %s", out)
	}
	// Twice in a row: an error, so a tail skipped every hour is seen.
	if st := run(sweepLast + sweepFloor - time.Second); st != 200 {
		t.Fatalf("out of time again: %d, want 200", st)
	}
	if out := took(); !strings.Contains(out, "level=ERROR") || !strings.Contains(out, "runs_in_a_row=2") {
		t.Fatalf("out of time twice, the log says: %s", out)
	}
	if st := run(time.Minute); st != 200 {
		t.Fatalf("with time: %d, want 200", st)
	}
	if out := took(); strings.Contains(out, "out of time") {
		t.Fatalf("with time, a phase was skipped: %s", out)
	}
	// A run that reached every phase starts the count again.
	if st := run(sweepLast + sweepFloor - time.Second); st != 200 {
		t.Fatalf("out of time after a whole run: %d", st)
	}
	if out := took(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "runs_in_a_row=1") {
		t.Fatalf("after a whole run, the log says: %s", out)
	}
}

// Ending grants cut by the run's own deadline is out of time like any other
// phase: the run answers 200 and names the phases it didn't reach, never a
// failure that hides them.
func TestEndingGrantsCutByTheDeadlineIsOutOfTimeNotAFailure(t *testing.T) {
	e := newEnv(t)
	var l logs
	e.s.Logger = slog.New(slog.NewTextHandler(&l, nil))
	e.s.KV = dueWaits{e.s.KV}
	var ev lambda.Event
	ev.RawPath = "/v1/sweep"
	ev.RequestContext.DomainName = lambda.ScheduleDomain
	ev.RequestContext.HTTP.Method = "POST"
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(sweepLast+sweepFloor+time.Second))
	defer cancel()
	res, err := lambda.Serve(ctx, e.s.Handler(), ev)
	if err != nil {
		t.Fatal(err)
	}
	out := l.String()
	if res.StatusCode != 200 || !strings.Contains(out, "sweep: ending grants stopped at the run's deadline") || !strings.Contains(out, "kept sign-ins") || !strings.Contains(out, "stored answers") {
		t.Fatalf("%d, the log says: %s", res.StatusCode, out)
	}
}

// dueWaits is a store whose read of the grants' deadlines waits until its
// context ends.
type dueWaits struct{ store.KV }

func (k dueWaits) QueryTo(ctx context.Context, pk, maxSK string) ([]store.Item, error) {
	if pk == pkDue {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return k.KV.QueryTo(ctx, pk, maxSK)
}
