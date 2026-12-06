package planque

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/kiff/planque/internal/logerr"
)

// KIFF's operator switches (GET /v1/switches): an operator turns one off in
// KIFF, audited, and planque stops what it names within switchEvery, with no
// deploy. planque reads them with the account's connector key, at most once
// every switchEvery, and counts a switch off when it can't read them: never
// "last known on". It never writes one.

// errHostedPaused: KIFF's hosted_browser switch reads off (or unread).
var errHostedPaused = errors.New("the hosted browser is paused")

// hostedPaused says KIFF's hosted_browser switch keeps planque's hosted
// browser from opening, resuming or acting on anything for tenant now: only
// with KIFFSwitches, and off whenever the switch reads off or can't be read.
// Every way into a hosted session asks it: an agent's call (callBrowser), a
// sign-in view's start, a hand-over view's start, each view request, and the
// pay task's claim.
func (s *Server) hostedPaused(ctx context.Context, tenant string) bool {
	return s.KIFFSwitches && !s.switchOn(ctx, tenant, SwitchHostedBrowser)
}

// SwitchHostedBrowser is KIFF's switch for planque's hosted browser.
const SwitchHostedBrowser = "hosted_browser"

// switchEvery is how long a read of the switches stands; a failed read
// stands only switchRetry, so one account's unreadable key, or one slow
// answer, pauses the others for a second at most. switchWait bounds a read,
// so a slow KIFF never holds the calls behind it.
var (
	switchEvery = 10 * time.Second
	switchRetry = time.Second
	switchWait  = 2 * time.Second
)

type switchRead struct {
	mu   sync.Mutex
	at   time.Time
	on   map[string]bool
	read bool
}

// switchOn says whether KIFF's switch name is on, reading the switches again
// when the last read is older than switchEvery. Off when they can't be read,
// or KIFF doesn't name it.
func (s *Server) switchOn(ctx context.Context, tenant, name string) bool {
	s.switches.mu.Lock()
	defer s.switches.mu.Unlock()
	stands := switchEvery
	if !s.switches.read {
		stands = switchRetry
	}
	if s.switches.at.IsZero() || s.now().Sub(s.switches.at) >= stands {
		s.switches.at = s.now()
		s.switches.on, s.switches.read = nil, false
		if key, err := s.connectorKey(ctx, tenant); err != nil {
			s.log().WarnContext(ctx, "KIFF's switches unread: the connector key couldn't be read; counting them off", slog.String("tenant", tenant), logerr.Err(err))
		} else {
			read, cancel := context.WithTimeout(ctx, switchWait)
			on, err := s.KIFF.Switches(read, key)
			cancel()
			if err != nil {
				s.log().WarnContext(ctx, "KIFF's switches unread; counting them off", logerr.Err(err))
			} else {
				s.switches.on, s.switches.read = on, true
			}
		}
	}
	return s.switches.read && s.switches.on[name]
}
