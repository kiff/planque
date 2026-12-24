package planque

import (
	"context"
	"errors"
	"testing"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/lambda"
)

// readsAhead counts what planque's schedule has it read.
type readsAhead struct {
	connector.Provider
	n   int
	err error
}

func (p *readsAhead) ReadAhead(ctx context.Context) error {
	if _, bounded := ctx.Deadline(); !bounded {
		return errors.New("no end to it")
	}
	p.n++
	return p.err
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
