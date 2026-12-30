package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// How each call ended, by app, so planque's operator learns that an app broke before a person does. One line a call says
// the app, whether it looked or changed something, how it ended, how long it took and how long its answer is, and nothing
// of anyone: no account, taf, connection, argument, answer or address. One row an app keeps the last hour it worked. It's
// all written after the call, and decides nothing.

// How a call ended.
const (
	endRight     = "right"          // the app answered
	endByUs      = "refused_by_us"  // planque sent nothing, or didn't pass the answer on: why is planque's own code
	endByApp     = "refused_by_app" // the app, or the service that reaches it, answered no: why is its status alone
	endSignedOut = "signed_out"     // the app takes the sign-in no more
	endNoAnswer  = "no_answer"      // not reached, or the answer was lost
)

// anotherApp is an app planque's catalog doesn't name. Its address could name a person's company, so it's never said.
const anotherApp = "another app"

// ending is what one call leaves of how it ended, noted as it goes.
type ending struct {
	look, known bool    // whether it only looked, once its permit is read
	ended       bool    // it ended here: not an answer repeated from the record
	repeated    bool    // the record answered: no call was made
	state       string  // as finish recorded it
	status      int     // the app's own HTTP status, when it gave one
	signedOut   bool    // the app refused the sign-in itself
	none        string  // planque's code for a call that was sent and has no answer of the app's to pass on (saysNone)
	refused     *appsNo // what planque saw of the app's own refusal
	busy        string  // why it was answered browser_busy, never said in the answer
	check       string  // which check refused its arguments, never said in the answer
	argument    string  // the one it's about, by its name alone
	out         wayOut  // whose words the answer holds, once the tool is known
	handed      bool    // a step went to its person, whose end is written onto this call's record (noteHandOutcome)
}

type endingKey struct{}

func withEnding(ctx context.Context) (context.Context, *ending) {
	e := &ending{}
	return context.WithValue(ctx, endingKey{}, e), e
}

// endingOf is ctx's, or one nobody reads.
func endingOf(ctx context.Context) *ending {
	if e, ok := ctx.Value(endingKey{}).(*ending); ok {
		return e
	}
	return &ending{}
}

// answerSays is what a tool's answer says of itself: an error, and planque's own code when planque refused it.
func answerSays(res any) (failed bool, code string) {
	raw, err := json.Marshal(res)
	if err != nil {
		return true, ""
	}
	var a struct {
		IsError    bool `json:"isError"`
		Structured struct {
			RefusedBy string `json:"refused_by"`
			Code      string `json:"code"`
		} `json:"structuredContent"`
	}
	if json.Unmarshal(raw, &a) != nil {
		return true, ""
	}
	if a.Structured.RefusedBy != "connection" {
		return a.IsError, ""
	}
	return a.IsError, a.Structured.Code
}

// how is the call's ending and planque's code with it, if any.
func (e *ending) how(res any) (end, code string) {
	failed, code := answerSays(res)
	switch {
	case e.signedOut || code == CodeSignedOut:
		return endSignedOut, ""
	case code == CodeVendorUnreachable:
		return endNoAnswer, code
	case code == contract.CodeWaitsAtApp:
		return endByApp, code
	case code == CodeServiceRefused:
		return endByApp, code
	case !e.ended || e.state == OpNotSent || code != "" && code != contract.CodeAnswerLost:
		return endByUs, code
	case e.status >= 300:
		return endByApp, ""
	case e.state == OpUnknown:
		return endNoAnswer, ""
	case failed:
		return endByApp, ""
	}
	return endRight, ""
}

// broken says an ending is the app's fault or ours, whoever called: it answered 5xx, or not at all, or planque couldn't
// read what it describes. A refusal of the call itself, and one person's sign-in that ended, say nothing of the app.
func broken(end, code string, status int) bool {
	return end == endNoAnswer || end == endByApp && status >= 500 || end == endByUs && code == CodeDefinitionUnread
}

// answerBytes is how long the text of an answer is, which says whether whoever reads it had it whole: the reader's own
// limit is on that text.
func answerBytes(res any) int {
	raw, err := json.Marshal(res)
	if err != nil {
		return 0
	}
	var a struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &a) != nil {
		return 0
	}
	n := 0
	for _, c := range a.Content {
		n += len(c.Text)
	}
	return n
}

// noteCall writes the call's line, and its app's row when the row changes. It runs once the answer is written, and
// nothing it meets reaches the call.
func (s *Server) noteCall(ctx context.Context, g *Grant, e *ending, res any, took time.Duration) {
	if e.repeated {
		return
	}
	end, code := e.how(res)
	app := cmp.Or(s.appSlug(g), anotherApp)
	if g.Request.Kind == KindBrowser {
		app = "browser" // whatever the site
	}
	does := "unread" // refused before its permit was read
	if e.known && e.look {
		does = "look"
	} else if e.known {
		does = "change"
	}
	line := []any{slog.String("app", app), slog.String("does", does), slog.String("end", end),
		slog.Int64("ms", took.Milliseconds()), slog.Int("answer_bytes", answerBytes(res)), slog.Bool("sent", e.ended && e.state != OpNotSent)}
	if code != "" {
		line = append(line, slog.String("code", code))
	}
	if code == browser.CodeBrowserBusy && e.busy != "" {
		line = append(line, slog.String("busy", e.busy))
	}
	if code == CodeArgumentsRefused && e.check != "" {
		line = append(line, slog.String("check", e.check))
		if e.argument != "" {
			line = append(line, slog.String("argument", e.argument))
		}
	}
	if end == endByApp && e.status != 0 {
		line = append(line, slog.Int("status", e.status))
	}
	s.log().InfoContext(ctx, "call ended", line...)
	bad := broken(end, code, e.status)
	if app == anotherApp || g.Request.Kind == KindBrowser || end != endRight && !bad {
		return // several apps under one name, or an ending that says nothing of the app
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), healthWait)
	defer cancel()
	s.noteApp(ctx, app, bad)
}

const (
	// healthPK holds one row an app, by its slug, and nothing else: whoever draws the table of apps may read this key
	// alone.
	healthPK = "APPHEALTH"
	// healthWait is the most a row's read and write may take, together.
	healthWait = 300 * time.Millisecond
	// failingAfter bad endings in a row, none right between, the first and the last at least failingOver apart, are an
	// app that's failing: with a few calls a day a share of them says nothing, and one bad minute isn't three.
	failingAfter = 3
	failingOver  = 10 * time.Minute
	// workedEvery is how often a right call is written while all is well.
	workedEvery = time.Hour
)

// appHealth is what planque keeps of an app: nobody is in it.
type appHealth struct {
	Worked  time.Time `json:"worked,omitzero"` // the hour a call last ended right
	Bad     int       `json:"bad,omitempty"`   // bad endings in a row since
	Since   time.Time `json:"since,omitzero"`  // the first of them
	Failing bool      `json:"failing,omitempty"`
}

// next is h after one more call, whether that's worth a write, and whether the app began to fail or works again with it.
func (h appHealth) next(now time.Time, bad bool) (n appHealth, write, began, over bool) {
	now = now.UTC()
	if !bad {
		n = appHealth{Worked: now.Truncate(workedEvery)}
		return n, h.Bad > 0 || h.Failing || n.Worked.After(h.Worked), false, h.Failing
	}
	if h.Failing {
		return h, false, false, false // said already
	}
	n = h
	if n.Bad++; n.Bad == 1 {
		n.Since = now
	}
	n.Bad = min(n.Bad, failingAfter)
	n.Failing = n.Bad >= failingAfter && now.Sub(n.Since) >= failingOver
	return n, n != h, n.Failing, false
}

// noteApp keeps app's row, and says once that it began to fail, and once that it works again: deploy/aws.sh has an alarm
// on those two lines' exact words. Two calls that end at once
// don't write over each other: the second reads the row again, and then lets go.
func (s *Server) noteApp(ctx context.Context, app string, bad bool) {
	for range 2 {
		var h appHealth
		it, err := getDoc(ctx, s.KV, healthPK, app, &h)
		cond := store.Cond{Ver: &it.Ver}
		if errors.Is(err, errNotFound) {
			cond = store.Cond{NotExists: true}
		} else if err != nil {
			s.log().WarnContext(ctx, "an app's row not read", slog.String("app", app), logerr.Err(err))
			return
		}
		n, write, began, over := h.next(s.now(), bad)
		if !write {
			return
		}
		err = putDoc(ctx, s.KV, store.Item{PK: healthPK, SK: app, Ver: it.Ver + 1}, n, cond)
		if errors.Is(err, store.ErrCondition) {
			continue
		}
		if err != nil {
			s.log().WarnContext(ctx, "an app's row not kept", slog.String("app", app), logerr.Err(err))
			return
		}
		if began {
			s.log().WarnContext(ctx, "an app is failing", slog.String("app", app), slog.Int("calls", n.Bad), slog.String("since", n.Since.Format("2006-01-02 15:04Z")))
		}
		if over {
			s.log().WarnContext(ctx, "an app works again", slog.String("app", app), slog.String("failed_since", h.Since.Format("2006-01-02 15:04Z")))
		}
		return
	}
}
