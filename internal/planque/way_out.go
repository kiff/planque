package planque

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/kiff/planque/internal/connector"
)

// The one way out for what an app says. Every end of a call leaves through finish, whichever way the app is connected and
// however the call ended (done, refused, unknown, not sent), and finish asks wayOut.leaves; an app's event and planque's own
// log ask it too. What builds an answer cuts nothing itself: it hands on what the app said, so an end written one day can't
// forget to. TestEveryEndOfACallLeavesByOneWay holds that.

// wayOut is whose words a call's answer holds: the app by KIFF's name for it, its address (none on a managed connection,
// which the provider answers for), the tool, and what was asked. The zero wayOut is an app planque doesn't know.
type wayOut struct {
	managed, page   bool
	host, app, tool string
	was             asked
}

func (s *Server) wayOutOf(g *Grant, t GrantedTool, was asked) wayOut {
	switch {
	case g.Request.Browser != nil || g.Request.Kind == KindBrowser:
		return wayOut{page: true} // a page's words, masked where they're read (browser.Mask)
	case t.Connector != nil:
		return wayOut{managed: true, app: t.Connector.Toolkit, tool: t.Connector.Slug, was: was}
	case g.Request.API != nil:
		return wayOut{host: hostOf(g.Request.API.Base), app: s.appSlug(g), tool: t.Tool, was: was}
	}
	app := s.appSlug(g)
	return wayOut{host: serverOf(g), app: app, tool: cutAs(app, t.ToolRequest, was.args), was: was}
}

// cutAs is the name KIFF's rows know an answer of t by. A vendor's own server may have one broad tool for its whole API: the
// operation the grant pins on it, or the one the call names, is then what was asked, where a row says how its answer is cut.
func cutAs(app string, t ToolRequest, args json.RawMessage) string {
	op := pinnedOperation(t)
	if op == "" {
		var called ToolRequest
		if json.Unmarshal(args, &called.Fixed) == nil {
			op = pinnedOperation(called)
		}
	}
	// By its letters and digits alone, as KIFF reads it.
	if op = linkFieldName(op); op != "" {
		if _, _, listed := connector.KIFFLookLinks(app, op); listed {
			return op
		}
	}
	return t.Tool
}

// leaves is a call's result as it may go to the taf, and into planque's record of it.
func (o wayOut) leaves(res any) any {
	switch {
	case o.page:
		return res
	case !o.managed || isErrorResult(res):
		return withoutLinksIn(o.host, o.app, o.tool, o.was, res)
	}
	// A managed app's answer is the text of its one text block, and a file it answered stands beside it.
	m, ok := res.(map[string]any)
	if !ok {
		return withoutLinksIn(o.host, o.app, o.tool, o.was, res)
	}
	text := func(s string) string {
		if out, ok := withoutLinks(o.app, o.tool, o.was, json.RawMessage(s)); ok {
			return string(out)
		}
		return o.words(s)
	}
	switch blocks := m["content"].(type) {
	case []map[string]string:
		for _, b := range blocks {
			b["text"] = text(b["text"])
		}
	case []any:
		for _, b := range blocks {
			switch b := b.(type) {
			case map[string]string:
				b["text"] = text(b["text"])
			case map[string]any:
				if t, ok := b["text"].(string); ok {
					b["text"] = text(t)
				}
				if f, ok := b["resource"].(map[string]any); ok {
					o.file(f)
				}
			}
		}
	}
	return m
}

// reads says whether a managed app's answer can be read, for what it holds to be left out.
func (o wayOut) reads(data json.RawMessage) bool {
	_, err := readAnswer(data)
	return err == nil || o.was.handsOver || len(bytes.TrimSpace(data)) == 0
}

// words is what an app said that isn't a tool's answer: why it refused, as planque's own log takes it.
func (o wayOut) words(said string) string {
	out, _ := refusalCutter(o.host, o.app, said).cut(said).(string)
	return withoutEntryLinks(out)
}

// message is a text somebody wrote in the app, or keeps in it: a link in it is left out as from a mail, and a field only
// where the app is its own.
func (o wayOut) message(said string) string {
	c := &cutter{never: heldFields(o.app, o.host), text: true}
	out, _ := c.cut(said).(string)
	return withoutEntryLinks(out)
}

// file is a file a call answered whole, as withFile embeds it. What isn't text can't be read for what it holds here: that's
// weighed where KIFF decides whether such a read asks.
func (o wayOut) file(f map[string]any) {
	kind, _ := f["mimeType"].(string)
	blob, _ := f["blob"].(string)
	if !strings.HasPrefix(kind, "text/") {
		return
	}
	if b, err := base64.StdEncoding.DecodeString(blob); err == nil {
		f["blob"] = base64.StdEncoding.EncodeToString([]byte(o.message(string(b))))
	}
}

// event is what an app sent by itself, or ok false when it can't be read.
func (o wayOut) event(data json.RawMessage) (json.RawMessage, bool) {
	return withoutLinks(o.app, o.tool, asked{look: true}, data)
}
