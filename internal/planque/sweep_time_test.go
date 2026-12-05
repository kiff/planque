package planque

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/lambda"
)

// The hourly sweep's purchase cards and tokens run first: a card or token
// past its case mustn't wait for a quieter hour.
func TestTheHourlySweepRunsCardsAndTokensFirst(t *testing.T) {
	var ended int
	var err error
	phases := (&Server{}).sweepPhases(&ended, &err)
	if len(phases) < 3 || phases[0].name != "cards" || phases[1].name != "tokens" || phases[2].name != "grants" {
		names := []string{}
		for _, p := range phases {
			names = append(names, p.name)
		}
		t.Fatalf("phases %v; want cards, tokens, grants first", names)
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
	if st := run(sweepLast + sweepFloor - time.Second); st != 200 {
		t.Fatalf("out of time: %d, want 200", st)
	}
	out := l.String()
	if !strings.Contains(out, "sweep: out of time, the rest waits for the next run") || !strings.Contains(out, "cards") || !strings.Contains(out, "stored answers") {
		t.Fatalf("out of time, the log says: %s", out)
	}
	l.mu.Lock()
	l.b.Reset()
	l.mu.Unlock()
	if st := run(time.Minute); st != 200 {
		t.Fatalf("with time: %d, want 200", st)
	}
	if strings.Contains(l.String(), "out of time") {
		t.Fatalf("with time, a phase was skipped: %s", l.String())
	}
}
