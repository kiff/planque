package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/url"
	"strings"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// A browse_act that ended without a known outcome (a step failed after the
// steps before it ran, or the page after it couldn't be sent) leaves a mark
// on each of its steps that can send, as a pay that ended unknown marks its
// checkout (armPay): a later call in the same run that would press the same
// step on the same page is refused before anything runs, so the taf can't
// press again blind. The mark is keyed by what the person reads (the step's
// kind, label and form, and the page's address with no query or fragment),
// never by a ref, which a new read renumbers. It lasts for the run: another
// run, or the same step on another page, isn't refused. With no run (a
// direct call), it lapses after unknownKept.

// actUnsureMark is the kept mark: what was pressed, where, and when.
type actUnsureMark struct {
	Site  string `json:"site"`
	Label string `json:"label"`
	Step  int    `json:"step"`
	At    string `json:"at"`
}

// stepSends is whether st can send something: any click (a page's script
// can send on a button the read doesn't mark as a submit), Enter, or a fill
// the read marks as sending. A select, a check, a scroll, back and a plain
// fill send nothing, so they're never marked and a taf can still fix a form.
func stepSends(st browser.Step) bool {
	switch {
	case st.Click != "":
		return true
	case st.Press != "":
		return st.Key == "Enter"
	case st.Fill != "":
		return st.Submits
	}
	return false
}

// actUnsureAddress is the page's address as a mark keys it: scheme, host and
// path, with no query or fragment (a session id in the query doesn't make it
// another page).
func actUnsureAddress(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + u.EscapedPath()
}

// skActUnsure is a mark's key: the grant, the run, the page and the step as
// the person reads it.
func skActUnsure(grant, run, page string, st browser.Step) string {
	kind := "click"
	switch {
	case st.Press != "":
		kind = "press:" + st.Key
	case st.Fill != "":
		kind = "fill"
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{run, actUnsureAddress(page), kind, strings.TrimSpace(st.Label), string(st.Form)}, "\x00")))
	return "ACTUNSURE#" + grant + "#" + hex.EncodeToString(sum[:12])
}

// markActUnsure keeps a mark on each step that can send among steps[:upTo+1],
// each on the page it ran on (on[i]). A write that fails is tried once more;
// past that it's best effort, said in the log: the answer already tells the
// taf not to repeat it.
func (s *Server) markActUnsure(ctx context.Context, g *Grant, run string, steps []browser.Step, on []string, upTo int) {
	for i := 0; i <= upTo && i < len(steps) && i < len(on); i++ {
		st := steps[i]
		if !stepSends(st) {
			continue
		}
		it := store.Item{PK: tenantPK(g.Tenant), SK: skActUnsure(g.ID, run, on[i], st), Ver: 1, TTL: s.now().Add(unknownKept).Unix()}
		m := actUnsureMark{Site: browser.Site(on[i]), Label: browser.MaskShown(st.Label, ""), Step: i + 1, At: s.now().UTC().Format("2006-01-02T15:04:05Z")}
		err := putDoc(ctx, s.KV, it, m, store.Cond{})
		if err != nil {
			err = putDoc(ctx, s.KV, it, m, store.Cond{})
		}
		if err != nil {
			s.log().WarnContext(ctx, "a step whose outcome isn't known wasn't marked", slog.String("grant", g.ID), logerr.Err(err))
		}
	}
}

// actUnsure is whether st, about to run on page, is a step a call in this run
// ended unknown on. A mark that can't be read fails closed: the step doesn't run.
func (s *Server) actUnsure(ctx context.Context, g *Grant, run, page string, st browser.Step) (marked bool, unread bool) {
	if !stepSends(st) {
		return false, false
	}
	var m actUnsureMark
	switch it, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skActUnsure(g.ID, run, page, st), &m); {
	case err == nil:
		return it.TTL == 0 || it.TTL > s.now().Unix(), false
	case err == errNotFound:
		return false, false
	default:
		s.log().WarnContext(ctx, "a step's unknown mark couldn't be read", slog.String("grant", g.ID), logerr.Err(err))
		return false, true
	}
}

// actUnknownData is the structured part of an act that ended unknown: the
// code a pay that ended unknown carries, the step, how many ran and the site.
func actUnknownData(res map[string]any, step, ran int, page string) map[string]any {
	res["structuredContent"] = map[string]any{"code": browser.CodeOutcomeUnknown, "step": step, "steps_run": ran, "site": browser.Site(page), "sent": true}
	return res
}
