package browser

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// A one-time code's labels (codeLabels), read as the owner's Chrome reads them: mask.js joins one kind's words (named,
// your…) of every language into one alternation, the longest pattern first, a bounded label's (any language not in
// credentialJoined) before a joined one's, and tries them in that order. codeLabelSet holds them in that order, and a
// label is matched rune by rune: case folded as Unicode's simple folding does (unicode.SimpleFold), white space inside
// it as any run of white space, an apostrophe as either apostrophe, a Turkish i as i, I or İ.

// codeTurkic are the languages whose labels read an i as İ too, since simple folding never takes İ to i.
var codeTurkic = map[string]bool{"tr": true, "az": true}

type codeTokenKind int

const (
	codeRune     codeTokenKind = iota // the rune, case folded
	codeExact                         // the rune as written
	codeTurkishI                      // i, I or İ
	codeSpaces                        // one or more white space characters
	codeQuote                         // ' or ’
)

type codeToken struct {
	kind codeTokenKind
	r    rune
}

// codeLabel is one word of a kind, as a sequence of tokens. A bounded label has no letter or digit just before it or
// just after it, a mark or a ZWNJ not counting, and takes the marks after it; a joined one has no boundary.
type codeLabel struct {
	toks   []codeToken
	joined bool
}

// codeLabelSet is one kind's labels in Chrome's order, indexed by what their first and last runes fold to.
type codeLabelSet struct {
	first, last map[rune][]*codeLabel // bounded labels, then joined ones, each in order
	split       map[rune]int          // where first's joined labels start
}

// codeWordPattern is word as mask.js writes it into its pattern (codeWord): its order among the others is by this.
func codeWordPattern(word, lang string) string {
	p := regexp.MustCompile(`[.*+?^${}()|[\]\\]`).ReplaceAllString(word, `\$0`)
	if codeTurkic[lang] {
		p = strings.ReplaceAll(p, "i", "[iİ]")
	}
	p = regexp.MustCompile(jsSpaceClass+`+`).ReplaceAllString(p, `\s+`)
	return regexp.MustCompile(`['’]`).ReplaceAllString(p, `['’]`)
}

// codeTokens is word as tokens.
func codeTokens(word, lang string, folded bool) []codeToken {
	var toks []codeToken
	for _, r := range word {
		switch {
		case jsSpace(r):
			if len(toks) == 0 || toks[len(toks)-1].kind != codeSpaces {
				toks = append(toks, codeToken{kind: codeSpaces})
			}
		case r == '\'' || r == '’':
			toks = append(toks, codeToken{kind: codeQuote})
		case r == 'i' && codeTurkic[lang]:
			toks = append(toks, codeToken{kind: codeTurkishI})
		case folded:
			toks = append(toks, codeToken{kind: codeRune, r: r})
		default:
			toks = append(toks, codeToken{kind: codeExact, r: r})
		}
	}
	return toks
}

// newCodeLabelSet is the labels of one kind (a codeLists field by its fixture key) in every language: those matched
// folded, or those matched as written (CaseSensitive).
func newCodeLabelSet(kind string, folded bool) codeLabelSet {
	type entry struct {
		pattern string
		label   *codeLabel
	}
	var bounded, joined []entry
	seen := map[[2]string]bool{}
	for lang, lists := range codeLabels {
		for _, w := range lists.kind(kind) {
			if slices.Contains(lists.CaseSensitive, w) == folded {
				continue
			}
			j := credentialJoined[lang]
			p := codeWordPattern(w, lang)
			key := [2]string{p, map[bool]string{true: "joined"}[j]}
			if seen[key] {
				continue
			}
			seen[key] = true
			e := entry{p, &codeLabel{toks: codeTokens(w, lang, folded), joined: j}}
			if j {
				joined = append(joined, e)
			} else {
				bounded = append(bounded, e)
			}
		}
	}
	// mask.js sorts by length, then by the patterns themselves, in UTF-16 code units as JavaScript counts and compares.
	order := func(a, b entry) int {
		ua, ub := utf16.Encode([]rune(a.pattern)), utf16.Encode([]rune(b.pattern))
		if len(ua) != len(ub) {
			return len(ub) - len(ua)
		}
		return slices.Compare(ua, ub)
	}
	slices.SortFunc(bounded, order)
	slices.SortFunc(joined, order)
	set := codeLabelSet{first: map[rune][]*codeLabel{}, last: map[rune][]*codeLabel{}, split: map[rune]int{}}
	for _, group := range [][]entry{bounded, joined} {
		for _, e := range group {
			for _, k := range e.label.keys(e.label.toks[0]) {
				set.first[k] = append(set.first[k], e.label)
				if !e.label.joined {
					set.split[k] = len(set.first[k])
				}
			}
			for _, k := range e.label.keys(e.label.toks[len(e.label.toks)-1]) {
				set.last[k] = append(set.last[k], e.label)
			}
		}
	}
	return set
}

func (c codeLists) kind(kind string) []string {
	switch kind {
	case "named":
		return c.Named
	case "your":
		return c.Your
	case "your_after":
		return c.YourAfter
	case "word":
		return c.Word
	case "is":
		return c.Is
	case "other":
		return c.Other
	}
	panic("no such kind of code label: " + kind)
}

// keys are what a rune a token accepts folds to (foldKey).
func (l *codeLabel) keys(t codeToken) []rune {
	switch t.kind {
	case codeTurkishI:
		return []rune{foldKey('i'), foldKey('İ')}
	case codeQuote:
		return []rune{'\'', '’'}
	case codeSpaces:
		panic("a code label starts or ends with white space")
	}
	return []rune{foldKey(t.r)}
}

// foldKey is the least rune that r folds with.
func foldKey(r rune) rune {
	k := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		k = min(k, f)
	}
	return k
}

func foldEqual(r, t rune) bool {
	if r == t {
		return true
	}
	for f := unicode.SimpleFold(t); f != t; f = unicode.SimpleFold(f) {
		if f == r {
			return true
		}
	}
	return false
}

func (t codeToken) accepts(r rune) bool {
	switch t.kind {
	case codeRune:
		return foldEqual(r, t.r)
	case codeExact:
		return r == t.r
	case codeTurkishI:
		return r == 'i' || r == 'I' || r == 'İ'
	case codeQuote:
		return r == '\'' || r == '’'
	}
	return false
}

// at are the labels that may start at s[i], in order: the bounded ones only when no letter or digit stands before i.
func (set codeLabelSet) at(s string, i int) []*codeLabel {
	r, w := utf8.DecodeRuneInString(s[i:])
	if w == 0 {
		return nil
	}
	k := foldKey(r)
	ls := set.first[k]
	if !codeBoundaryBefore(s, i) {
		return ls[set.split[k]:]
	}
	return ls
}

// endingAt are the labels that may end at s[:i], in order.
func (set codeLabelSet) endingAt(s string, i int) []*codeLabel {
	r, w := utf8.DecodeLastRuneInString(s[:i])
	if w == 0 {
		return nil
	}
	return set.last[foldKey(r)]
}

// match is where l, starting at s[i], ends, the marks after a bounded label taken; false when it doesn't match there or
// a letter or digit follows it.
func (l *codeLabel) match(s string, i int) (int, bool) {
	for _, t := range l.toks {
		r, w := utf8.DecodeRuneInString(s[i:])
		if t.kind == codeSpaces {
			if w == 0 || !jsSpace(r) {
				return 0, false
			}
			i = spacesEnd(s, i)
			continue
		}
		if w == 0 || !t.accepts(r) {
			return 0, false
		}
		i += w
	}
	if l.joined {
		return i, true
	}
	e := marksAfter(s, i)
	if r, w := utf8.DecodeRuneInString(s[e:]); w > 0 && (unicode.IsLetter(r) || unicode.IsNumber(r)) {
		return 0, false
	}
	return e, true
}

// matchBack says l ends at s[:i], with no letter or digit before a bounded label.
func (l *codeLabel) matchBack(s string, i int) bool {
	for k := len(l.toks) - 1; k >= 0; k-- {
		t := l.toks[k]
		r, w := utf8.DecodeLastRuneInString(s[:i])
		if t.kind == codeSpaces {
			if w == 0 || !jsSpace(r) {
				return false
			}
			for i > 0 {
				r, w := utf8.DecodeLastRuneInString(s[:i])
				if !jsSpace(r) {
					break
				}
				i -= w
			}
			continue
		}
		if w == 0 || !t.accepts(r) {
			return false
		}
		i -= w
	}
	return l.joined || codeBoundaryBefore(s, i)
}

// codeBoundaryBefore says no letter or digit stands before s[i:], past any marks and ZWNJs.
func codeBoundaryBefore(s string, i int) bool {
	r, w := utf8.DecodeLastRuneInString(s[:marksBefore(s, i)])
	return w == 0 || !unicode.IsLetter(r) && !unicode.IsNumber(r)
}

func codeMark(r rune) bool { return r == '‌' || unicode.Is(unicode.M, r) }

func marksBefore(s string, i int) int {
	for i > 0 {
		r, w := utf8.DecodeLastRuneInString(s[:i])
		if !codeMark(r) {
			break
		}
		i -= w
	}
	return i
}

func marksAfter(s string, i int) int {
	for i < len(s) {
		r, w := utf8.DecodeRuneInString(s[i:])
		if !codeMark(r) {
			break
		}
		i += w
	}
	return i
}
