package planque

import (
	"context"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kiff/planque/internal/browser"
)

// maxFormMarksLogged is how many distinct form marks one page logs.
const maxFormMarksLogged = 8

// logFormMarks logs a read page's form marks as names alone, one line each:
// the method, the action's host, the enctype, each field's name with how
// many times it goes, and how many of the mark's keys it carries: four, two, or
// one, the host alone. Never
// a field's value or label, nor the action's path or query. So a mark's
// shape on a live page reads from the log, with no run record read.
func (s *Server) logFormMarks(ctx context.Context, g *Grant, tool string, page browser.Page) {
	var marks []*browser.FormMark
	for _, f := range page.Fields {
		marks = append(marks, f.Form)
	}
	for _, c := range page.Controls {
		marks = append(marks, c.Form)
	}
	seen := map[string]bool{}
	for _, m := range marks {
		if m == nil || !browser.FormFields(*m) || len(seen) == maxFormMarksLogged {
			continue
		}
		host, to := "", m.Action
		if m.HostOnly() {
			to = m.Host
		}
		if u, err := url.Parse(to); err == nil {
			host = u.Hostname()
		}
		fields := make([]string, 0, len(m.Fields))
		for name, n := range m.Fields {
			fields = append(fields, strconv.Quote(name)+"×"+strconv.Itoa(n))
		}
		slices.Sort(fields)
		line := strings.Join(fields, " ")
		key := m.Method + " " + host + " " + m.Enctype + " " + line + " " + strconv.FormatBool(m.Search)
		if seen[key] {
			continue
		}
		seen[key] = true
		keys := 0
		for _, set := range []bool{m.Method != "", m.Action != "" || m.HostOnly(), m.Enctype != "", len(m.Fields) > 0, m.Search} {
			if set {
				keys++
			}
		}
		s.log().InfoContext(ctx, "browser form mark", slog.String("grant", g.ID), slog.String("tool", tool),
			slog.String("method", m.Method), slog.String("action_host", host), slog.String("enctype", m.Enctype),
			slog.String("fields", line), slog.Int("keys", keys))
	}
}
