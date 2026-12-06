package planque

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// unlistedPage is how many items one read of the count takes; unlistedBudget
// the most one run spends on it; unlistedLast the time it leaves the run's
// own deadline, for the write of its cursor; unlistedEvery how long a whole
// count waits before the next one starts.
const (
	unlistedPage   = 200
	unlistedBudget = 10 * time.Second
	unlistedLast   = 3 * time.Second
	unlistedEvery  = time.Hour
)

// unlistedProgress keeps the count between runs: where the scan stopped, and
// what it counted so far. A large table is counted over several runs, and the
// numbers are logged once the scan has read it all. A whole count leaves only
// when the next may start (After).
var unlistedProgress = store.Item{PK: "ONCE", SK: "browser-unlisted-count"}

type unlistedCount struct {
	Cursor string    `json:"cursor,omitempty"`
	Hosted int       `json:"hosted"`
	Chrome int       `json:"chrome"`
	After  time.Time `json:"after,omitempty"`
}

// countUnlisted carries on counting the live browser grants with no site
// list, from where the last run stopped, until the table is read or until.
// A whole count before unlistedEvery has passed reads nothing (due false).
// Asked before a site list was required, each is refused at every call
// (grantSitesRefusal) until the owner signs a list for it. Counts only, by
// driver, never an account or a grant. done says the scan reached the
// table's end: the counts are then whole, and the next starts unlistedEvery
// later.
func (s *Server) countUnlisted(ctx context.Context, until time.Time) (c unlistedCount, done, due bool, err error) {
	if _, err := getDoc(ctx, s.KV, unlistedProgress.PK, unlistedProgress.SK, &c); err != nil && !errors.Is(err, errNotFound) {
		return c, false, false, err
	}
	if c.Cursor == "" && s.now().Before(c.After) {
		return c, false, false, nil
	}
	if c.Cursor == "" {
		c = unlistedCount{}
	}
	for {
		// Before each page, the first too: a page and the cursor's write
		// must fit in what's left.
		if !s.now().Before(until) {
			return c, false, true, putDoc(ctx, s.KV, unlistedProgress, c, store.Cond{})
		}
		items, next, err := s.KV.ScanPage(ctx, "GRANT#", c.Cursor, unlistedPage)
		if err != nil {
			return c, false, true, err
		}
		for _, it := range items {
			var g Grant
			if json.Unmarshal(it.Doc, &g) != nil || !g.live() || g.Request.Browser == nil || len(g.Request.Browser.Sites) > 0 {
				continue
			}
			if g.Request.Browser.Driver == DriverExtension {
				c.Chrome++
			} else {
				c.Hosted++
			}
		}
		c.Cursor = next
		if next == "" {
			return c, true, true, putDoc(ctx, s.KV, unlistedProgress, unlistedCount{After: s.now().Add(unlistedEvery)}, store.Cond{})
		}
	}
}

// logUnlisted runs countUnlisted for at most unlistedBudget, within the run's
// own deadline, and logs the numbers once they're whole. The cards' sweep
// (every 5 minutes, done in well under a second) runs it after its own work:
// the hourly sweep already comes close to its function's time limit, and a
// count there could take it past.
func (s *Server) logUnlisted(ctx context.Context) {
	until := s.now().Add(unlistedBudget)
	if d, ok := ctx.Deadline(); ok && d.Add(-unlistedLast).Before(until) {
		until = d.Add(-unlistedLast)
	}
	if !s.now().Before(until) {
		return
	}
	c, done, due, err := s.countUnlisted(ctx, until)
	switch {
	case !due:
	case err != nil:
		s.log().WarnContext(ctx, "sweep: browser grants with no site list not counted yet", logerr.Err(err))
	case done:
		s.log().InfoContext(ctx, "sweep counted browser grants with no site list", slog.Int("hosted", c.Hosted), slog.Int("chrome", c.Chrome))
	default:
		s.log().InfoContext(ctx, "sweep: the count of browser grants with no site list carries on at the next sweep")
	}
}
