package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// A browser kept between two calls of its run, or for a held send's person,
// only waits, and what waits holds no site: another call may be on it. So
// planque gives the site back at the call's end, and the browser rests: its
// page stays as it was, and nothing it does by itself reaches a site until
// the next call has taken the site again and wakes it.

// RestContract is the worker contract that rests a session
// (/sessions/{id}/rest) and wakes it (/sessions/{id}/wake). planque gives a
// kept session's sites back only on a worker that reports it; on an older
// one a kept session holds them, since its page may still reach them.
const RestContract = 12

// ErrResting answers an act on a session that rests: nothing was done, a held
// send stays held, and a wake comes first.
var ErrResting = errors.New("resting")

// Rester is a session that can be kept with its network shut.
type Rester interface {
	// Rest shuts the session's network, keeps the session until until however
	// idle, and answers what a close does (Paced.ClosePace): its state, for
	// planque to seal, so a session that ends while it waits loses nothing;
	// and the worker's pace, each host's last page, with nothing of this
	// session's after it. A held send stays held.
	Rest(ctx context.Context, until time.Time) ([]byte, Pace, error)
	// Wake takes the pace of the pages opened meanwhile by other sessions,
	// keeps the session until until, and opens its network again. On an error
	// the network stays shut.
	Wake(ctx context.Context, until time.Time, pace Pace) error
}

// Rest rests the session at its worker.
func (r *remote) Rest(ctx context.Context, until time.Time) ([]byte, Pace, error) {
	var out struct {
		State json.RawMessage `json:"state"`
		Pace  Pace            `json:"pace"`
	}
	err := r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/rest", map[string]int{"seconds": keepSeconds(until)}, &out)
	return out.State, out.Pace, err
}

// Wake wakes the session at its worker.
func (r *remote) Wake(ctx context.Context, until time.Time, pace Pace) error {
	in := map[string]any{"seconds": keepSeconds(until)}
	if len(pace) > 0 {
		in["pace"] = pace
	}
	return r.do(ctx, http.MethodPost, "/sessions/"+r.id+"/wake", in, nil)
}

// keepSeconds is how long from now until until, in whole seconds, at least 1.
func keepSeconds(until time.Time) int {
	return max(1, int(time.Until(until).Seconds()+0.5))
}
