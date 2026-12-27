package planque

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kiff/planque/deploy/guides"
	"github.com/kiff/planque/internal/store"
)

// guideSlug is the app a catalog entry connects, as its guide is named: a
// provider's app by its toolkit (connector:composio:gmail → gmail), a
// reviewed entry by its name without its version or kind (pipedrive-key@1 →
// pipedrive, stripe → stripe).
func guideSlug(entry string) string {
	if _, toolkit, ok := connectorEntry(entry); ok {
		return strings.ToLower(toolkit)
	}
	name, _, _ := strings.Cut(entry, "@")
	return strings.TrimSuffix(strings.ToLower(name), "-key")
}

// catalogGuide answers an app's adapted guide, for an agent of the
// account, before any connection: GET /v1/accounts/{tenant}/catalog/{entry}/guide.
// Coach reads it before it offers or connects the app. It names no owner's
// data: it's the same for every account. With session, the chat it's read
// for, that chat isn't sent it again when it asks to connect the app.
func (s *Server) catalogGuide(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	chat := r.URL.Query().Get("session")
	if !askedInOK(chat) {
		writeErr(w, http.StatusBadRequest, askedInWant)
		return
	}
	entry := r.PathValue("entry")
	slug := guideSlug(entry)
	text, checked, ok := guides.Adapted(slug)
	if !ok {
		writeErr(w, http.StatusNotFound, "no guide for this app yet: read its catalog for its tools, what they return and the access each needs")
		return
	}
	if err := s.guideWasSent(r.Context(), tenant, cmp.Or(me.AgentID, askedByAccountKey), chat, guideMark(text)); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"entry": entry, "app": slug, "checked": checked, "guide": text})
}

// A guide says what an app can't do without and its own description doesn't,
// and it helps only somebody who has read it. Reading was left to whoever set
// a connection up, and one that didn't left out what a payment needs: the
// person signed, and the first payment was refused. So the guide comes with
// the answers to setting the app up: with its operations when they're asked
// for (apiOperations), on a page of its own (catalogGuide), and as the refusal to the first request of a chat that
// hasn't had it. planque keeps which chat it sent it to: whoever asks is never
// made to prove what planque knows.

// appGuide is an app's adapted guide as an agent setting up a connection to
// its API is sent it. Mark names this text: a request that carries it was made
// by somebody who had it, and a guide that changes is sent again. A chat is
// told no mark, since planque keeps that it was sent the guide (inChat).
type appGuide struct {
	App     string `json:"app"`
	Mark    string `json:"mark,omitempty"`
	Checked string `json:"checked"`
	Text    string `json:"guide"`
	Note    string `json:"note"`
}

// guideFor is guides.For; a test's own app has its guide through it.
var guideFor = guides.For

// guideOf is the name of the guide of g's app, "" when it has none: by its catalog entry, or, for one connected by its person's
// own key, by the address of its API. Coach reads the guides of an account's apps before it asks anything about a job.
func (s *Server) guideOf(g *Grant) string {
	if e := s.appEntry(g); e != "" {
		if slug := guideSlug(e); hasGuide(slug) {
			return slug
		}
	}
	if a := g.Request.API; a != nil {
		if at, ok := guideAt(a.Base); ok {
			return at.App
		}
	}
	return ""
}

func hasGuide(slug string) bool {
	_, _, ok := guides.Adapted(slug)
	return ok
}

// guideAt is the guide for the API at base, when the app has one.
func guideAt(base string) (appGuide, bool) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return appGuide{}, false
	}
	slug := guideFor(strings.TrimRight(u.Hostname(), "."))
	text, checked, ok := guides.Adapted(slug)
	if slug == "" || !ok {
		return appGuide{}, false
	}
	mark := guideMark(text)
	return appGuide{App: slug, Mark: mark, Checked: checked, Text: text,
		Note: "What this app can't do without, as data: set the tools by it, and send api.guide \"" + mark + "\" with the request."}, true
}

// inChat is g as chat is sent it, with nothing to send back; "" is no chat.
func (g appGuide) inChat(chat string) appGuide {
	if chat != "" {
		g.Mark, g.Note = "", "What this app can't do without, as data: set the tools by it."
	}
	return g
}

// guideMark names a guide's text.
func guideMark(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:4])
}

// guideUnread answers a request to connect the API at base from a chat that wasn't sent its guide: with the guide, and with
// what else is wrong with the request, so both are put right at once. It comes before the owner is asked anything. nil when
// the request carries the guide's mark, when that chat was sent this guide already, or when the app has none.
func (s *Server) guideUnread(ctx context.Context, tenant, asker, chat, base, mark string, fault *toolRefusal) (*toolRefusal, error) {
	g, ok := guideAt(base)
	if !ok || mark == g.Mark {
		return nil, nil
	}
	if sent, err := s.guideSent(ctx, tenant, asker, chat, g.Mark); err != nil || sent {
		return nil, err
	}
	if err := s.guideWasSent(ctx, tenant, asker, chat, g.Mark); err != nil {
		return nil, err
	}
	told := g.inChat(chat)
	msg := "nothing is asked for yet: this app has a guide, and it says what the app can't do without. Read it here, set each tool by it, and ask again"
	if told.Mark != "" {
		msg += " with api.guide \"" + told.Mark + "\""
	}
	msg += "."
	if fault != nil {
		msg += " Also put right: " + fault.Msg + "."
	}
	return &toolRefusal{Code: CodeCoachRequest, Field: "api.guide", Want: told.Mark, Msg: msg + "\n\n" + g.Text}, nil
}

// guideKept is how long a chat that was sent a guide counts as having it.
const guideKept = 24 * time.Hour

// skGuide is where it's kept that a chat of asker's was sent the guide of this mark. Another chat hasn't read it, so it
// has a line of its own.
func skGuide(asker, chat, mark string) string { return "GUIDE#" + mark + "#" + asker + "#" + chat }

// guideSent says whether that chat was sent the guide of this mark: never so of a request from no chat.
func (s *Server) guideSent(ctx context.Context, tenant, asker, chat, mark string) (bool, error) {
	it, ok, err := s.KV.Get(ctx, tenantPK(tenant), skGuide(asker, chat, mark))
	return ok && s.now().Unix() < it.TTL, err
}

// guideWasSent keeps, for a day, that the chat was sent the guide: which guide and which chat, and nothing of the request. A
// request from no chat says nothing of who read it, so nothing is kept.
func (s *Server) guideWasSent(ctx context.Context, tenant, asker, chat, mark string) error {
	if chat == "" {
		return nil
	}
	return s.KV.Put(ctx, store.Item{PK: tenantPK(tenant), SK: skGuide(asker, chat, mark), Doc: []byte("{}"), TTL: s.now().Add(guideKept).Unix()}, store.Cond{})
}
