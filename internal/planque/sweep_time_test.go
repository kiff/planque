package planque

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/spt"
	"github.com/kiff/planque/internal/store"
)

// What ends something runs first: purchase cards and tokens past their case,
// telling KIFF of sign-outs it missed, revoking sign-ins no live grant uses,
// and deleting screenshots and answers past their time. Ending grants, whose
// time has no bound of its own, comes after them.
func TestTheHourlySweepRunsWhatEndsSomethingFirst(t *testing.T) {
	var ended int
	var err error
	names := phaseNames((&Server{}).sweepPhases(&ended, &err))
	want := []string{"cards", "tokens", "sign-outs", "kept sign-ins", "chrome screenshots", "answers", "grants"}
	if len(names) < len(want) || strings.Join(names[:len(want)], ",") != strings.Join(want, ",") {
		t.Fatalf("phases %v; want %v first", names, want)
	}
}

// With too little of its run left, the hourly sweep starts no phase: it
// names the phases it didn't reach and answers, never killed in the middle
// of one. With time, it runs them all and names none.
func TestTheHourlySweepStopsCleanlyWhenItsRunIsOutOfTime(t *testing.T) {
	e := newEnv(t)
	var l logLines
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

// Ending grants that never ends takes only its share: every other phase
// still runs in the same run, sign-outs and the revocations first, and ending
// grants, cut again by the run's own deadline, is out of time, never a failure
// that hides it. The run's last line names each phase and the time it took.
func TestEndingGrantsThatNeverEndsLeavesTheOtherPhasesTheirTime(t *testing.T) {
	e := newEnv(t)
	var l logLines
	e.s.Logger = slog.New(slog.NewTextHandler(&l, nil))
	e.s.KV = dueWaits{e.s.KV}
	var ev lambda.Event
	ev.RawPath = "/v1/sweep"
	ev.RequestContext.DomainName = lambda.ScheduleDomain
	ev.RequestContext.HTTP.Method = "POST"
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(sweepLast+sweepFloor+2*time.Second))
	defer cancel()
	res, err := lambda.Serve(ctx, e.s.Handler(), ev)
	if err != nil {
		t.Fatal(err)
	}
	out := l.String()
	if res.StatusCode != 200 || !strings.Contains(out, "sweep: a phase stopped at its time") || !strings.Contains(out, "phase=grants") {
		t.Fatalf("%d, the log says: %s", res.StatusCode, out)
	}
	// Only ending grants is left for the next run: every other phase ran.
	if !strings.Contains(out, "skipped=[grants]") {
		t.Fatalf("a phase other than ending grants was skipped: %s", out)
	}
	// The sweep's own last line, before the request's: the run's times.
	var last string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if !strings.Contains(line, "msg=request ") {
			last = line
		}
	}
	if !strings.Contains(last, "sweep: done") {
		t.Fatalf("the sweep's last line isn't the run's times: %s", last)
	}
	var ended int
	var perr error
	for _, name := range phaseNames(e.s.sweepPhases(&ended, &perr)) {
		if !strings.Contains(last, strings.ReplaceAll(name, " ", "_")+"=") {
			t.Fatalf("the last line doesn't name %q: %s", name, last)
		}
	}
}

// A slow phase before sign-outs takes only its share too: with reading the
// purchase tokens never ending, a sign-out KIFF missed is still told again in
// the same run, and only the tokens are left for the next.
func TestASlowPhaseBeforeSignOutsStillLetsThemRun(t *testing.T) {
	e := newEnv(t)
	var l logLines
	e.s.Logger = slog.New(slog.NewTextHandler(&l, nil))
	e.s.Tokens = &spt.Client{}
	// A sign-out note whose grant is gone: telling it again drops it.
	note := store.Item{PK: pkTell, SK: time.Now().UTC().Format(time.RFC3339) + "#tnt_test#grt_gone", Doc: []byte("{}")}
	if err := e.s.KV.Put(context.Background(), note, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	e.s.KV = tokensWait{e.s.KV}
	var ev lambda.Event
	ev.RawPath = "/v1/sweep"
	ev.RequestContext.DomainName = lambda.ScheduleDomain
	ev.RequestContext.HTTP.Method = "POST"
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(sweepLast+sweepFloor+2*time.Second))
	defer cancel()
	res, err := lambda.Serve(ctx, e.s.Handler(), ev)
	if err != nil {
		t.Fatal(err)
	}
	out := l.String()
	if res.StatusCode != 200 || !strings.Contains(out, "skipped=[tokens]") {
		t.Fatalf("%d, only the tokens should wait, the log says: %s", res.StatusCode, out)
	}
	left, err := e.s.KV.Query(context.Background(), pkTell, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("sign-outs didn't run behind the slow tokens: %d notes left", len(left))
	}
}

// A phase's share on the first pass is an equal part of what the run has
// left among the phases still to run, never past the run's own deadline.
func TestAPhasesShareIsAnEqualPartOfWhatsLeft(t *testing.T) {
	now := time.Now()
	run, cancel := context.WithDeadline(context.Background(), now.Add(12*time.Second))
	defer cancel()
	for _, c := range []struct {
		left int
		want time.Duration
	}{{12, time.Second}, {3, 4 * time.Second}, {1, 12 * time.Second}} {
		ctx, done := sweepShare(run, now, c.left)
		d, _ := ctx.Deadline()
		done()
		if got := d.Sub(now); got != c.want {
			t.Fatalf("%d phases left: a share of %v, want %v", c.left, got, c.want)
		}
	}
	// No deadline (a test, a local run): the run's own context.
	ctx, done := sweepShare(context.Background(), now, 3)
	defer done()
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("a share with no run deadline has one")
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

// tokensWait is a store whose read of the purchase tokens waits until its
// context ends.
type tokensWait struct{ store.KV }

func (k tokensWait) Query(ctx context.Context, pk, prefix string) ([]store.Item, error) {
	if pk == pkIssuing && prefix == "TOKEN#" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return k.KV.Query(ctx, pk, prefix)
}
