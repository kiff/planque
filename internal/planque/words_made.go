package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// The sentences an approval's words are.
const (
	saidAsked  = "asked"  // asked for, with nothing signed in
	saidNamed  = "named"  // signed in, naming the account
	saidChosen = "chosen" // with its tools chosen
	saidAdded  = "added"  // with tools added to the ones it has, not decided yet
	// saidSignedOut is a connection its app signed out, asked again: that the app did, then the words of a request asked with
	// nothing signed in, since that's what a yes does. Never stored as what a grant says: it's how one reads while signed out.
	saidSignedOut = "signed out"
	// saidBackOnLive is a connection its app signed out whose yes takes up the live sign-in the person's other tafs use at the
	// same account (takesUp): no new sign-in.
	saidBackOnLive = "back on live"
)

// saidAs makes each sentence from a grant's record alone.
var saidAs = map[string]func(w words.Approval, g *Grant) string{
	saidAsked:  func(w words.Approval, g *Grant) string { return requestText(w, g.Request, false, "") },
	saidNamed:  func(w words.Approval, g *Grant) string { return accountWords(w, g.Request, accountLabel(g)) },
	saidChosen: chosenText,
	saidBackOnLive: func(w words.Approval, g *Grant) string {
		return fmt.Sprintf(w.SignedOutF, vendorName(g)) + fmt.Sprintf(w.BackOnLiveF, accountLabel(g.takesUp)) +
			connectorTextSaid(w, g.Request, true) + appWords(w, g.Request)
	},
	saidSignedOut: func(w words.Approval, g *Grant) string {
		return fmt.Sprintf(w.SignedOutF, vendorName(g)) + requestText(w, g.Request, false, "")
	},
	saidAdded: func(w words.Approval, g *Grant) string {
		had := min(len(g.Connected), len(g.Request.Tools))
		return additionText(w, g.Request.Tools[had:], g.Connected, g.Catalog) + chosenText(w, g)
	},
}

func chosenText(w words.Approval, g *Grant) string {
	return requestText(w, g.Request, true, accountLabel(g), g.Catalog...)
}

// says sets which sentence g's words are from now on.
func (g *Grant) says(said string) {
	g.Said = said
	_, g.Text = g.sayingIn(said, "en")
}

// saying is which sentence g's words are now. Tools added and decided since are its tools.
func (g *Grant) saying() string {
	if g.Said == saidAdded && g.Status != StatusPending {
		return saidChosen
	}
	return cmp.Or(g.Said, saidAsked)
}

// wording is the sentence g's words are as a person reads them now: its own, but where a yes signs it in anew at its vendor (its
// vendor signed it out, said first, or that new sign-in is approved and not back yet), the words of a request asked with nothing
// signed in, since that's what the yes does; never those of the day it was made on a sign-in it held then ("already signed in … no second
// sign-in"). Once the vendor's callback names the account, the words name it, as for any sign-in.
func (g *Grant) wording() string {
	switch {
	case g.Status == StatusNeedsReconnect && g.takesUp != nil:
		return saidBackOnLive
	case g.Status == StatusNeedsReconnect:
		return saidSignedOut
	case g.Reconnect && g.Status == StatusApproved:
		return saidAsked
	}
	return g.saying()
}

// UnmarshalJSON reads a record, and one from before Said as what it says: nothing past here meets a record without it.
func (g *Grant) UnmarshalJSON(doc []byte) error {
	type record Grant
	if err := json.Unmarshal(doc, (*record)(g)); err != nil {
		return err
	}
	if g.Said == "" {
		g.before = true
		g.Said = g.saidFrom()
		// Its callback named the account, and it waits for its confirm: until then it was asked in the words of the ask.
		if g.Status == StatusSignedIn && g.Said == saidNamed {
			g.SaidBefore = saidAsked
		}
	}
	return nil
}

// saidFrom is the sentence that the English words of a record from before are, whatever marks its names stand between; when they're none of ours any more, it's what
// its steps say.
func (g *Grant) saidFrom() string {
	for _, one := range []string{saidAsked, saidNamed, saidChosen, saidAdded} {
		if _, text := g.sentenceIn(one, "en"); words.Named(text) == words.Named(g.Text) {
			return one
		}
	}
	if len(g.Request.Tools) == 0 || !g.SignedIn {
		return saidAsked
	}
	return saidChosen
}

// sayingIn is what g says in lang: its sentence, that it's the first to do more than look where it is, and whether the money
// its tools move is real.
func (g *Grant) sayingIn(said, lang string) (in, text string) {
	in, text = g.sentenceIn(said, lang)
	if g.OnlyLooked && g.changes() {
		text = strings.TrimRight(text, "\n") + "\n" + words.FirstChangeIn(in)
	}
	if real := g.moneyMode(in); real != "" {
		text = strings.TrimRight(text, "\n") + "\n" + real
	}
	return in, text
}

// moneyMode is the line that says whether the money g's tools move is real, in lang, or "" where none moves any. Where nobody
// says, for an app whose keys never do too, it's to be taken as real. A page in a browser has no mode of its own.
func (g *Grant) moneyMode(lang string) string {
	if g.Request.Kind == KindBrowser || !slices.ContainsFunc(g.Request.Tools, func(t ToolRequest) bool { return !t.ReadOnly && (t.AmountArg != "" || t.AmountLookup != nil) }) {
		return ""
	}
	w := words.MoneyModeIn(lang)
	switch g.mode() {
	case "live":
		return w.Real
	case "test":
		return w.Test
	}
	return w.Unknown
}

// sentenceIn is that sentence of g in lang, and the language it's in: English for one planque doesn't speak. A record no words
// can be made from is shown in the English ones it keeps, so it never takes an owner's list down.
func (g *Grant) sentenceIn(said, lang string) (in, text string) {
	defer func() {
		if recover() != nil {
			in, text = "en", g.Text
		}
	}()
	if !slices.Contains(words.Languages, lang) {
		lang = "en"
	}
	return lang, saidAs[said](words.Approve(lang), g)
}

// leaveKeptWords writes again each of gs from before Said, once: its record then has the sentence, and no longer the words in
// every language. One that can't be written now is written at the next list.
func (s *Server) leaveKeptWords(ctx context.Context, gs []*Grant) {
	old := slices.DeleteFunc(slices.Clone(gs), func(g *Grant) bool { return !g.before })
	_ = store.SideBySide(len(old), func(i int) error {
		saved := *old[i]
		saved.says(saved.saying())
		saved.before = false
		if err := s.saveGrant(ctx, &saved); err != nil {
			s.log().InfoContext(ctx, "kept words not left yet", slog.String("grant", saved.ID), logerr.Err(err))
			return nil
		}
		*old[i] = saved
		return nil
	})
}
