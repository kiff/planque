package planque

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"

	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/profile"
)

// What a taf writes to somebody outside says that an AI agent wrote it, in a
// field of the message's own (kiff.dev's privacy page promises it, without
// exception). A request can fix every word of a message, and the taf then sets
// none: the line has nowhere to stand. Where the line is due (lineDue), such a
// tool is refused when it's asked for, and a call of one approved before that is
// refused before anything is sent. Everywhere else a fixed text is the person's
// own business: a calendar entry always called "Delivery" writes to nobody.

// fixedWordsWhy is why, and the way on.
const fixedWordsWhy = "every word it writes is fixed, so the line that says an AI agent wrote it has nowhere to stand: leave its text open, as one of the tool's arguments, and say in the taf's instructions what it writes"

// lineDue says whether what t writes carries that line, by the facts tafs cloud
// asks for it on, never by a name: on an API-key connection (byKey), any write
// with text fields; on an app signed in to, one whose signed profile says it
// sends to people outside, or drafts what will be sent to them unless it says
// it stays inside. A signed profile that can't be read says nothing, and the
// log says so: until it's read, what the tool writes goes without the line.
func (s *Server) lineDue(ctx context.Context, byKey bool, signed json.RawMessage, t ToolRequest) bool {
	if byKey {
		return true
	}
	if len(signed) == 0 {
		return false
	}
	p, err := profile.Parse(signed)
	if err != nil {
		s.log().WarnContext(ctx, "a signed profile can't be read: the AI line is taken as not due", slog.String("tool", t.Tool), logerr.Err(err))
		return false
	}
	for _, o := range p.Operations {
		if o.Tool != t.Name && (t.Name != "" || o.Tool != t.Tool) {
			continue
		}
		var outside *bool
		if o.Resource != nil {
			outside = o.Resource.Outside
		}
		return o.Effect == profile.EffectSends && outside != nil && *outside || o.Effect == profile.EffectDraft && (outside == nil || *outside)
	}
	return false
}

// byKey says whether g is reached by a key, on its app's own description.
func byKey(g *Grant) bool { return g.Request.API != nil && g.Request.Connector == nil }

// fixedWhole says whether a call of t writes words the request fixed, and none
// of the taf's: a text field of the vendor's schema is fixed, and no other is
// the taf's to set. A tool that declares the amount it moves is a payment, which
// may fix its description.
func (t ToolRequest) fixedWhole(schema json.RawMessage) bool {
	if len(t.Fixed) == 0 || t.ReadOnly || movesAmount(t) {
		return false
	}
	if own, sure := textFields(schema, t.settable, t.readBy); !sure || len(own) > 0 {
		return false
	}
	fixed, sure := textFields(schema, func(path string) (string, bool) { return path, t.fixes(path) }, t.readBy)
	return !sure || len(fixed) > 0
}

// wordsFixed logs a call refused for that: a taf at work was stopped. At setup
// the refusal is logged with its code already (writeRefusal).
func (s *Server) wordsFixed(ctx context.Context, grant, tool string) {
	s.log().InfoContext(ctx, "call refused", slog.String("grant", grant), slog.String("tool", tool), slog.String("code", refWordsFixed), slog.String("why", fixedWordsWhy))
}

// fixedWordsListed refuses each of tools that's fixed whole where the line
// is due, each by its schema as listed. A tool nothing lists yet (before a
// sign-in) is judged when its tools are set, or at its call.
func fixedWordsListed(tools []ToolRequest, listed []CatalogTool, due func(ToolRequest) bool) *toolRefusal {
	var refused faults
	for _, t := range tools {
		i := slices.IndexFunc(listed, func(c CatalogTool) bool { return c.Name == t.Tool })
		if i < 0 || listed[i].ReadOnly || !due(t) || !t.fixedWhole(listed[i].InputSchema) {
			continue
		}
		refused.add(&toolRefusal{Code: refWordsFixed, Tool: refTool(t), Field: "fixed_arguments", Want: "the text among the tool's arguments",
			Msg: t.Tool + " can't be asked for this way: " + fixedWordsWhy})
	}
	return refused.refusal()
}
