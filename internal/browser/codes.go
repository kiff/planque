package browser

import (
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// What MaskShown masks after the shared vector's rules and the labelled re-read, as the owner's Chrome does (mask.js
// maskText): a Bearer token, then a one-time code. tafs cloud masks the same codes in a page Coach reads; its cases are
// testdata/one-time-codes.json, vendored byte for byte.

// jsPattern is a pattern written for JavaScript, with \s read as JavaScript reads it (jsSpaceClass).
func jsPattern(p string) string { return strings.ReplaceAll(p, `\s`, jsSpaceClass) }

var (
	// bearerToken is a value after Bearer and any white space, a line break too.
	bearerToken = regexp.MustCompile(jsPattern(`\bBearer\s+([A-Za-z0-9._~+/-]{10,}=*)`))
	// authHeaderBefore is an Authorization header's name ending the text before a Bearer token.
	authHeaderBefore = regexp.MustCompile(jsPattern(`(?i)authorization\s*:\s*$`))
)

const (
	// bearerLong is the length from which a Bearer value goes whatever its shape.
	bearerLong = 16
	// authHeaderReach is how far before Bearer, in UTF-16 units as Chrome counts, an Authorization header is read.
	authHeaderReach = 40
)

// maskBearer is s with each Bearer token masked: one shaped as a token, 16 or more characters, or after an
// Authorization header. Only a short word stays ("Bearer authentication").
func maskBearer(s string) string {
	if !strings.Contains(s, "Bearer") {
		return s
	}
	var b strings.Builder
	at := 0
	for _, m := range bearerToken.FindAllStringSubmatchIndex(s, -1) {
		v := s[m[2]:m[3]]
		if tokenShaped(v) || len(v) >= bearerLong || authHeaderBefore.MatchString(s[utf16Back(s, m[0], authHeaderReach):m[0]]) {
			b.WriteString(s[at:m[2]])
			b.WriteString(maskedValue)
			at = m[3]
		}
	}
	if at == 0 {
		return s
	}
	b.WriteString(s[at:])
	return b.String()
}

// utf16Back is the offset in s of the start of the n UTF-16 units before at, or less when a character would cross it.
func utf16Back(s string, at, n int) int {
	for at > 0 {
		r, w := utf8.DecodeLastRuneInString(s[:at])
		u := utf16.RuneLen(r)
		if u < 0 {
			u = 1
		}
		if u > n {
			break
		}
		n -= u
		at -= w
	}
	return at
}

// A one-time code written in a page's text ("Your verification code is 482913", "123456 is your login code", "votre
// code est 4821", "認証コード：482913", "رمز التحقق الخاص بك هو ٤٨٢٩١٣"): the digits go, the words stay, as the owner's Chrome
// (mask.js maskCodes) and tafs cloud (page-codes.ts) mask them. The cases and each language's words are kiff/tafs
// runtime/test/fixtures/one-time-codes.json's (codeLabels).
//
// A code is 4 to 8 decimal digits of any script (digitZeros), or two groups of 3 or 4 joined by a space (a non-breaking
// or thin one too) or a dash, with no digit just before or after, and no other digit group a dash joins to it (a phone
// number's "090-1234-5678" stays). It's masked after a phrase that names a one-time code, within 40 characters that hold
// no digit; after a bare code word joined to it by ":", "：", "=" or the language's "is", with an optional "your" before
// the word or after it; or, written first, before "is your … code". A word for another kind of code just before the code
// word (postal, promo, error…) keeps it.
//
// A label has no letter or digit just before or after it, a mark or a ZWNJ not counting, and the marks after it are its
// own (so "कोडों:" is the code word with its ending, and "कोडिंग" another word); in a joined script (credentialJoined) it
// has no boundary. Case folds as Unicode's simple folding does, a Turkish or Azerbaijani label's i is also İ, and a word in
// CaseSensitive is matched as written. Chrome reads these as regular expressions with lookbehind, which Go's don't have,
// so codeMatcher tries the same alternatives in the same order, as a backtracking engine would.

// codeAfter is what follows a code written first: "482913 is your Acme verification code", "G-482913 est votre code".
var codeAfter = regexp.MustCompile(jsPattern(`(?i)^\s+(?:is|est|es|ist)\s+(?:your|votre|ton|tu|su|ihr|dein)\b[^\n]{0,40}?(?:code|código|codigo|otp|passcode|password)\b`))

// codeReach is how many characters, none a digit, may stand between a named code and its digits.
const codeReach = 40

var (
	codeNamedSet = newCodeLabelSet("named", true)
	codeExactSet = newCodeLabelSet("named", false)
	codeYourSet  = newCodeLabelSet("your", true)
	codeAfterSet = newCodeLabelSet("your_after", true)
	codeWordSet  = newCodeLabelSet("word", true)
	codeIsSet    = newCodeLabelSet("is", true)
	codeOtherSet = newCodeLabelSet("other", true)
)

// maskCodes is s with each one-time code's digits masked, its words kept: a code named for what it is, then a bare code
// word with "is" or ":", then a name matched as written, then a code written first, each read on what the one before
// left, as Chrome reads them.
func maskCodes(s string) string {
	if !hasDigit(s) {
		return s
	}
	s = maskCodeSpans(s, func(s string, at int) (int, int) { return codeNamedAt(s, at, codeNamedSet) })
	s = maskCodeSpans(s, codeWordAt)
	s = maskCodeSpans(s, func(s string, at int) (int, int) { return codeNamedAt(s, at, codeExactSet) })
	return maskCodesFirst(s)
}

func hasDigit(s string) bool {
	for _, r := range s {
		if digitOf(r) >= 0 {
			return true
		}
	}
	return false
}

// maskCodeSpans masks each code that match finds, searching on from the end of each match as a global regular
// expression does: match answers, for a match starting at at, where its digits start and where the match ends.
func maskCodeSpans(s string, match func(s string, at int) (int, int)) string {
	var spans [][2]int
	for at := 0; at < len(s); {
		if d, e := match(s, at); e >= 0 {
			spans = append(spans, [2]int{d, e})
			at = e
			continue
		}
		_, w := utf8.DecodeRuneInString(s[at:])
		at += w
	}
	return replaceSpans(s, spans, nil)
}

// codeNamedAt is a code named for what it is (a label of set) starting at at, then, within codeReach characters that
// hold no digit, its digits: where they start and end, or -1, -1.
func codeNamedAt(s string, at int, set codeLabelSet) (int, int) {
	for _, l := range set.at(s, at) {
		e, ok := l.match(s, at)
		if !ok {
			continue
		}
		for n := 0; n <= codeReach && e <= len(s); n++ {
			if end := codeDigitsAt(s, e); end >= 0 {
				return e, end
			}
			r, w := utf8.DecodeRuneInString(s[e:])
			if w == 0 || digitOf(r) >= 0 {
				break
			}
			e += w
		}
	}
	return -1, -1
}

// codeWordAt is a bare code word starting at at, or a "your" there and the word after it and white space, then an
// optional "your" after the word, then "is" (and an optional colon) or one of : ： =, then the code's digits: where they
// start and end, or -1, -1. A word for another kind of code just before the code word (codeOtherBefore) keeps it.
func codeWordAt(s string, at int) (int, int) {
	for _, l := range codeYourSet.at(s, at) {
		e, ok := l.match(s, at)
		if !ok {
			continue
		}
		if p := spacesEnd(s, e); p > e {
			if d, end := codeWordRest(s, p); end >= 0 {
				return d, end
			}
		}
	}
	return codeWordRest(s, at)
}

func codeWordRest(s string, at int) (int, int) {
	if codeOtherBefore(s, at) {
		return -1, -1
	}
	for _, l := range codeWordSet.at(s, at) {
		e, ok := l.match(s, at)
		if !ok {
			continue
		}
		p := spacesEnd(s, e)
		for _, a := range codeAfterSet.at(s, p) {
			if e2, ok := a.match(s, p); ok {
				if d, end := codeJoinerAt(s, e2); end >= 0 {
					return d, end
				}
			}
		}
		if d, end := codeJoinerAt(s, e); end >= 0 {
			return d, end
		}
	}
	return -1, -1
}

// codeJoinerAt is white space, then "is" with white space and an optional colon after it, or one of : ： =, then white
// space and the code's digits.
func codeJoinerAt(s string, at int) (int, int) {
	p := spacesEnd(s, at)
	for _, l := range codeIsSet.at(s, p) {
		e, ok := l.match(s, p)
		if !ok {
			continue
		}
		e = spacesEnd(s, e)
		if r, w := utf8.DecodeRuneInString(s[e:]); r == ':' || r == '：' {
			if d := spacesEnd(s, e+w); codeDigitsAt(s, d) >= 0 {
				return d, codeDigitsAt(s, d)
			}
		}
		if d := spacesEnd(s, e); codeDigitsAt(s, d) >= 0 {
			return d, codeDigitsAt(s, d)
		}
	}
	if r, w := utf8.DecodeRuneInString(s[p:]); r == ':' || r == '：' || r == '=' {
		if d := spacesEnd(s, p+w); codeDigitsAt(s, d) >= 0 {
			return d, codeDigitsAt(s, d)
		}
	}
	return -1, -1
}

// codeOtherBefore says a word for another kind of code ends just before at, after any marks and white space.
func codeOtherBefore(s string, at int) bool {
	q := at
	for q > 0 {
		r, w := utf8.DecodeLastRuneInString(s[:q])
		if !jsSpace(r) {
			break
		}
		q -= w
	}
	q = marksBefore(s, q)
	for _, l := range codeOtherSet.endingAt(s, q) {
		if l.matchBack(s, q) {
			return true
		}
	}
	return false
}

func spacesEnd(s string, i int) int {
	for i < len(s) {
		r, w := utf8.DecodeRuneInString(s[i:])
		if !jsSpace(r) {
			break
		}
		i += w
	}
	return i
}

// codeDigitsAt answers where a code starting at s[d] ends, as two groups of 3 or 4 joined by one separator, else as one
// run of 4 to 8: no digit, nor a digit and a dash, just before it, and no digit, nor a dash and a digit, just after; -1
// when it isn't one.
func codeDigitsAt(s string, d int) int {
	if r, w := utf8.DecodeLastRuneInString(s[:d]); w > 0 && (digitOf(r) >= 0 || r == '-' && digitBefore(s, d-w)) {
		return -1
	}
	pair, single := codeDigits(s, d)
	for _, e := range []int{pair, single} {
		if e >= 0 && !digitAfter(s, e) {
			return e
		}
	}
	return -1
}

func digitBefore(s string, i int) bool {
	r, w := utf8.DecodeLastRuneInString(s[:i])
	return w > 0 && digitOf(r) >= 0
}

// digitAfter says a digit, or a dash and a digit, follows s[:e].
func digitAfter(s string, e int) bool {
	r, w := utf8.DecodeRuneInString(s[e:])
	if w > 0 && digitOf(r) >= 0 {
		return true
	}
	if r == '-' {
		r2, w2 := utf8.DecodeRuneInString(s[e+w:])
		return w2 > 0 && digitOf(r2) >= 0
	}
	return false
}

// maskCodesFirst masks each code written first, before "is your … code".
func maskCodesFirst(s string) string {
	v, at := iuView(s)
	var spans [][2]int
	for d := 0; d < len(v); {
		r, w := utf8.DecodeRuneInString(v[d:])
		if digitOf(r) < 0 || digitBefore(v, d) || r == '-' {
			d += w
			continue
		}
		if r2, w2 := utf8.DecodeLastRuneInString(v[:d]); w2 > 0 && r2 == '-' && digitBefore(v, d-w2) {
			d += w
			continue
		}
		pair, single := codeDigits(v, d)
		found := false
		for _, e := range []int{pair, single} {
			if e >= 0 && !digitAfter(v, e) && codeAfter.MatchString(v[e:]) {
				spans = append(spans, [2]int{d, e})
				d, found = e, true
				break
			}
		}
		if !found {
			d += w
		}
	}
	return replaceSpans(s, spans, at)
}

// codeDigits answers where a code starting at s[d] could end, its digits of any script: as two groups of 3 or 4 joined
// by one separator, and as one run of 4 to 8; -1 when it isn't one. What stands before and after is codeDigitsAt's.
func codeDigits(s string, d int) (pair, single int) {
	pair, single = -1, -1
	e, n := digitsEnd(s, d)
	if n >= 3 && n <= 4 {
		if r, w := utf8.DecodeRuneInString(s[e:]); w > 0 && strings.ContainsRune(" \u00a0\u2009\u202f-", r) {
			if e2, n2 := digitsEnd(s, e+w); n2 >= 3 && n2 <= 4 {
				pair = e2
			}
		}
	}
	if n >= 4 && n <= 8 {
		single = e
	}
	return pair, single
}

// digitsEnd is where the run of decimal digits at s[i] ends, and how many it holds.
func digitsEnd(s string, i int) (int, int) {
	n := 0
	for i < len(s) {
		r, w := utf8.DecodeRuneInString(s[i:])
		if digitOf(r) < 0 {
			break
		}
		i += w
		n++
	}
	return i, n
}

// iuView is s with ſ as s and the Kelvin sign as k, which JavaScript's case-insensitive Unicode patterns read as those
// letters and as word characters, and each of its bytes' offset in s (nil when it is s).
func iuView(s string) (string, []int) {
	if !strings.ContainsAny(s, "ſK") {
		return s, nil
	}
	var b strings.Builder
	at := make([]int, 0, len(s)+1)
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		switch r {
		case 'ſ':
			b.WriteByte('s')
			at = append(at, i)
		case 'K':
			b.WriteByte('k')
			at = append(at, i)
		default:
			b.WriteString(s[i : i+w])
			for k := range w {
				at = append(at, i+k)
			}
		}
		i += w
	}
	return b.String(), append(at, len(s))
}

// replaceSpans is s with each span (in order, apart, read on a view whose offsets are at) masked.
func replaceSpans(s string, spans [][2]int, at []int) string {
	if len(spans) == 0 {
		return s
	}
	var b strings.Builder
	from := 0
	for _, sp := range spans {
		i, j := sp[0], sp[1]
		if at != nil {
			i, j = at[i], at[j]
		}
		b.WriteString(s[from:i])
		b.WriteString(maskedValue)
		from = j
	}
	b.WriteString(s[from:])
	return b.String()
}
