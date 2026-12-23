package planque

import (
	"context"
	"log/slog"
	"strings"

	"github.com/kiff/planque/internal/words"
)

// saidAs are the sentences an approval's words are, each made from the grant's record alone: asked for, with nothing signed
// in; signed in, naming the account; with its tools chosen; and with tools added to the ones it has.
var saidAs = []struct {
	name string
	made func(w words.Approval, g *Grant) string
}{
	{"asked", func(w words.Approval, g *Grant) string { return requestText(w, g.Request, false, "") }},
	{"named", func(w words.Approval, g *Grant) string { return accountWords(w, g.Request, accountLabel(g)) }},
	{"chosen", chosenText},
	{"added", func(w words.Approval, g *Grant) string {
		had := min(len(g.Connected), len(g.Request.Tools))
		return additionText(w, g.Request.Tools[had:], g.Connected, g.Catalog) + chosenText(w, g)
	}},
}

func chosenText(w words.Approval, g *Grant) string {
	return requestText(w, g.Request, true, accountLabel(g), g.Catalog...)
}

// wordsMadeAs says which sentence g's kept words are, when made again now: "decided" when they still ask about tools that were
// added and connected since, "translated" when they're the same in English alone and not in lang, "none" when none of them. A
// record they can't be made from at all is "unmade", and never a list that doesn't come.
func wordsMadeAs(g *Grant, lang string) (as string) {
	defer func() {
		if recover() != nil {
			as = "unmade"
		}
	}()
	for _, s := range saidAs {
		if s.made(english, g) != g.Text {
			continue
		}
		if l, text := g.shown(lang); s.made(words.Approve(l), g) != text {
			return "translated"
		}
		return s.name
	}
	if g.Status == StatusConnected && strings.HasSuffix(g.Text, chosenText(english, g)) {
		return "decided"
	}
	return "none"
}

// countWordsMade logs, for the grants an owner's list read, how many of their kept words are the ones their records make
// today. Every record keeps its words in each language, and that's most of what a list weighs: this says whether they can be
// made when they're read, before anything rests on it. Counts, and nobody's id or words.
func (s *Server) countWordsMade(ctx context.Context, gs []grantView) {
	count := map[string]int{}
	for _, v := range gs {
		count[wordsMadeAs(v.of, v.Lang)]++
	}
	var said []any
	for _, name := range []string{"asked", "named", "chosen", "added", "decided", "translated", "none", "unmade"} {
		said = append(said, slog.Int(name, count[name]))
	}
	s.log().InfoContext(ctx, "an owner's list, its words made again", said...)
}
