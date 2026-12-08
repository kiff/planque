package browserworker

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// The pace handed on (browser.Pace): planque gives a session's start the
// pace the session before it closed with, from whichever task served it,
// and each close (and each health check) gives this task's pace back. So
// with more than one task, a site's spacing holds from one session to the
// next, as it does inside one task.

// paceAhead is how far past now a handed host's last page may be: a host
// planque counts as lost is handed as a page at the longest spacing from
// its close, so it's never later than that.
const paceAhead = 2 * MaxCrawlDelay

// seedPace takes a handed pace into the worker's: each host's last page is
// the later of the two. A pace over browser.PaceHosts hosts, a host's name
// over browser.PaceHostMax, a time older than robotsKept (long past any
// spacing) are left out; a time past paceAhead is taken as paceAhead.
func (l *Local) seedPace(ctx context.Context, p browser.Pace) error {
	if len(p) > browser.PaceHosts {
		return nil
	}
	now := time.Now()
	for host, ms := range p {
		if host == "" || len(host) > browser.PaceHostMax {
			continue
		}
		t := time.UnixMilli(ms)
		if now.Sub(t) > robotsKept {
			continue
		}
		if most := now.Add(paceAhead); t.After(most) {
			t = most
		}
		for {
			h := l.paceEntry(host)
			select {
			case h.sem <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
			if h.gone {
				<-h.sem
				continue
			}
			if t.After(h.last) {
				h.last = t
			}
			<-h.sem
			break
		}
	}
	return nil
}

// paceEntry is host's entry in the worker's pace, made if missing.
func (l *Local) paceEntry(host string) *hostRobots {
	l.paceMu.Lock()
	defer l.paceMu.Unlock()
	if l.pace == nil {
		l.pace = map[string]*hostRobots{}
	}
	h := l.pace[host]
	if h == nil {
		h = &hostRobots{sem: make(chan struct{}, 1)}
		l.pace[host] = h
	}
	return h
}

// PaceNow is the worker's pace: each host's last page within robotsKept,
// the latest browser.PaceHosts of them.
func (l *Local) PaceNow() browser.Pace {
	type hostAt struct {
		host string
		ms   int64
	}
	var all []hostAt
	now := time.Now()
	l.paceMu.Lock()
	for host, h := range l.pace {
		h.sem <- struct{}{}
		last := h.last
		<-h.sem
		if !last.IsZero() && now.Sub(last) <= robotsKept {
			all = append(all, hostAt{host, last.UnixMilli()})
		}
	}
	l.paceMu.Unlock()
	slices.SortFunc(all, func(a, b hostAt) int { return cmp.Compare(b.ms, a.ms) })
	out := browser.Pace{}
	for _, a := range all[:min(len(all), browser.PaceHosts)] {
		out[a.host] = a.ms
	}
	return out
}
