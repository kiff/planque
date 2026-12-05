package planque

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/kiff/planque/internal/store"
)

// unlistedPage is how many items one read of the count takes; unlistedBudget
// the most one sweep spends on it; unlistedLast the time it leaves the
// sweep's own deadline, for the write of its cursor.
const (
	unlistedPage   = 200
	unlistedBudget = 10 * time.Second
	unlistedLast   = 3 * time.Second
)

// unlistedProgress keeps the count between sweeps: where the scan stopped,
// and what it counted so far. A large table is counted over several sweeps,
// and the numbers are logged once the scan has read it all.
var unlistedProgress = store.Item{PK: "ONCE", SK: "browser-unlisted-count"}

type unlistedCount struct {
	Cursor string `json:"cursor,omitempty"`
	Hosted int    `json:"hosted"`
	Chrome int    `json:"chrome"`
}

// countUnlisted carries on counting the live browser grants with no site
// list, from where the last sweep stopped, until the table is read or
// until. Asked before a site list was required, each is refused at every
// call (grantSitesRefusal) until the owner signs a list for it. Counts only, by driver, never
// an account or a grant. done says the scan reached the table's end: the
// counts are then whole, and the next sweep starts again.
func (s *Server) countUnlisted(ctx context.Context, until time.Time) (c unlistedCount, done bool, err error) {
	if _, err := getDoc(ctx, s.KV, unlistedProgress.PK, unlistedProgress.SK, &c); err != nil && !errors.Is(err, errNotFound) {
		return c, false, err
	}
	for {
		items, next, err := s.KV.ScanPage(ctx, "GRANT#", c.Cursor, unlistedPage)
		if err != nil {
			return c, false, err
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
			_, _, err := s.KV.Delete(ctx, unlistedProgress.PK, unlistedProgress.SK)
			return c, true, err
		}
		if !s.now().Before(until) {
			return c, false, putDoc(ctx, s.KV, unlistedProgress, c, store.Cond{})
		}
	}
}

// logUnlisted runs countUnlisted for at most unlistedBudget, within the
// sweep's own deadline, and logs the numbers once they're whole. The sweep
// runs it last, so a slow scan never holds up its other work.
func (s *Server) logUnlisted(ctx context.Context) {
	until := s.now().Add(unlistedBudget)
	if d, ok := ctx.Deadline(); ok && d.Add(-unlistedLast).Before(until) {
		until = d.Add(-unlistedLast)
	}
	if !s.now().Before(until) {
		return
	}
	c, done, err := s.countUnlisted(ctx, until)
	switch {
	case err != nil:
		s.log().WarnContext(ctx, "sweep: browser grants with no site list not counted yet", slog.String("err", err.Error()))
	case done:
		s.log().InfoContext(ctx, "sweep counted browser grants with no site list", slog.Int("hosted", c.Hosted), slog.Int("chrome", c.Chrome))
	default:
		s.log().InfoContext(ctx, "sweep: the count of browser grants with no site list carries on at the next sweep")
	}
}
