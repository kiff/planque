package planque

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

// unlistedPage is how many items one read of the count takes, and
// unlistedBudget how long the count may take in one sweep.
const (
	unlistedPage   = 200
	unlistedBudget = 20 * time.Second
)

// countUnlisted counts the live browser grants with no site list: asked
// before a site list was required, each reaches any public site but those
// browser.AnySiteRefused names. Counts only, by driver, and never an
// account or a grant: the number says how many such grants a change to
// Site access meets. done is false when the budget ran out first, and then
// the counts are only part.
func (s *Server) countUnlisted(ctx context.Context) (hosted, chrome int, done bool, err error) {
	until := s.now().Add(unlistedBudget)
	cursor := ""
	for {
		items, next, err := s.KV.ScanPage(ctx, "GRANT#", cursor, unlistedPage)
		if err != nil {
			return hosted, chrome, false, err
		}
		for _, it := range items {
			var g Grant
			if json.Unmarshal(it.Doc, &g) != nil || !g.live() || g.Request.Browser == nil || len(g.Request.Browser.Sites) > 0 {
				continue
			}
			if g.Request.Browser.Driver == DriverExtension {
				chrome++
			} else {
				hosted++
			}
		}
		if next == "" {
			return hosted, chrome, true, nil
		}
		if !s.now().Before(until) {
			return hosted, chrome, false, nil
		}
		cursor = next
	}
}

// logUnlisted logs countUnlisted's numbers, once a sweep.
func (s *Server) logUnlisted(ctx context.Context) {
	hosted, chrome, done, err := s.countUnlisted(ctx)
	if err != nil {
		s.log().WarnContext(ctx, "sweep: browser grants with no site list not counted", slog.String("err", err.Error()))
		return
	}
	s.log().InfoContext(ctx, "sweep counted browser grants with no site list", slog.Int("hosted", hosted), slog.Int("chrome", chrome), slog.Bool("whole", done))
}
