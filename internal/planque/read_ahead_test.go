package planque

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/lambda"
)

// readsAhead counts what planque's schedule has it read.
type readsAhead struct {
	connector.Provider
	n       int
	newApps []string
	err     error
}

func (p *readsAhead) ReadAhead(ctx context.Context) ([]string, error) {
	if _, bounded := ctx.Deadline(); !bounded {
		return nil, errors.New("no end to it")
	}
	p.n++
	return p.newApps, p.err
}

// The five-minute schedule has each provider read its lists ahead, and one that fails stops nothing else. Nobody but the
// schedule starts it.
func TestTheScheduleReadsAppsAhead(t *testing.T) {
	e, _ := newConnectorFixture(t)
	p := &readsAhead{Provider: e.s.Connectors["composio"], err: errors.New("the provider is down")}
	e.s.Connectors["composio"] = p
	if st, _ := e.do("POST", "/v1/sweep/cards", nil, nil, ""); st != 404 || p.n != 0 {
		t.Fatalf("a request to the URL: %d, read ahead %d times", st, p.n)
	}
	var ev lambda.Event
	ev.RawPath, ev.RequestContext.DomainName, ev.RequestContext.HTTP.Method = "/v1/sweep/cards", lambda.ScheduleDomain, "POST"
	if res, err := lambda.Serve(context.Background(), e.s.Handler(), ev); err != nil || res.StatusCode != 200 || p.n != 1 {
		t.Fatalf("the schedule: %d %s %v, read ahead %d times", res.StatusCode, res.Body, err, p.n)
	}
}

// An app the provider adds is open to everybody from then on, so planque's log names it for somebody to judge.
func TestANewAppIsNamedForSomebodyToJudge(t *testing.T) {
	e, _ := newConnectorFixture(t)
	var log bytes.Buffer
	e.s.Logger = slog.New(slog.NewJSONHandler(&log, nil))
	e.s.Connectors["composio"] = &readsAhead{Provider: e.s.Connectors["composio"], newApps: []string{"newbank"}}
	e.s.readAhead(context.Background())
	if got := log.String(); strings.Count(got, `"app":"newbank"`) != 1 || !strings.Contains(got, `"level":"WARN"`) {
		t.Errorf("logged %s", got)
	}
	// A line that nobody is told of guards nothing: the alarm reads it by its exact words.
	b, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	var line struct{ Msg string }
	for _, l := range strings.Split(log.String(), "\n") {
		if strings.Contains(l, `"app":"newbank"`) {
			_ = json.Unmarshal([]byte(l), &line)
		}
	}
	if line.Msg == "" || !strings.Contains(string(b), `{ $.msg = "`+line.Msg+`" }`) {
		t.Errorf("deploy/aws.sh has no alarm on %q", line.Msg)
	}
}
