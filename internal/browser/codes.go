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
// code est 4821", "tu código es 4821", "Ihr Code lautet 4821"): the digits go, the words stay. A code is 4 to 8 ASCII
// digits, or two groups of 3 or 4 joined by a space (a non-breaking or thin one too) or a dash, with no digit next to
// it. A postal, order or promo code stays.
const (
	codeNamed = `(?:verification|security|confirmation|authentication|login|log-in|sign-in|signin|one-time|one time|access|2fa|mfa|otp)\s+code` +
		`|one-time\s+password|otp|passcode|code\s+(?:de\s+(?:vérification|verification|confirmation|sécurité|securite|connexion|validation)|à\s+usage\s+unique)` +
		`|código\s+de\s+(?:verificación|verificacion|confirmación|confirmacion|seguridad|acceso|validación|validacion|un\s+solo\s+uso)` +
		`|(?:bestätigungs|verifizierungs|sicherheits|anmelde|einmal|authentifizierungs)code`
	codeYour = `(?:your|votre|ton|tu|su|ihr|dein)`
	codeWord = `(?:code|código|codigo)`
)

var (
	// codeNamedAt is a code named for what it is, then its first digit within 40 characters, on its line or the
	// next: "verification code for Acme: 482913".
	codeNamedAt = regexp.MustCompile(jsPattern(`(?i)\b(?:` + codeNamed + `)\b[^\d]{0,40}?\d`))
	// codeWordAt is a bare "code" with "is" or ":" right after it, then its first digit: "your code is 4821",
	// "code: 4821". Its group is the word code, for codeOther.
	codeWordAt = regexp.MustCompile(jsPattern(`(?i)\b(?:` + codeYour + `\s+)?(` + codeWord + `)\s*(?:(?:is|est|es|ist|lautet)\s*:?|[:=])\s*\d`))
	// codeAfter is what follows a code written first: "482913 is your Acme verification code", "G-482913 est votre code".
	codeAfter = regexp.MustCompile(jsPattern(`(?i)^\s+(?:is|est|es|ist)\s+` + codeYour + `\b[^\n]{0,40}?(?:code|código|codigo|otp|passcode|password)\b`))
)

// codeOther are the words that make a bare "code" another kind of code, one white space before it.
var codeOther = []string{"postal", "zip", "post", "area", "country", "promo", "discount", "coupon", "gift", "tracking", "product", "error", "status", "order", "source", "tax", "reference", "ref"}

// maskCodes is s with each one-time code's digits masked, its words kept: a code named for what it is, then a bare
// "code" with "is" or ":", then a code written first, each read on what the one before left, as Chrome reads them.
func maskCodes(s string) string {
	if !strings.ContainsAny(s, "0123456789") {
		return s
	}
	s = maskCodesAfter(s, codeNamedAt, false)
	s = maskCodesAfter(s, codeWordAt, true)
	return maskCodesFirst(s)
}

// maskCodesAfter masks the code that follows each of re's matches, which end at its first digit. JavaScript reads
// these patterns case-insensitively with Unicode, where ſ and the Kelvin sign are word characters, so they're read
// on iuView. A match whose code isn't one is passed over from its next character, as a regular expression would.
func maskCodesAfter(s string, re *regexp.Regexp, other bool) string {
	v, at := iuView(s)
	var spans [][2]int
	for p := 0; p <= len(v); {
		m := re.FindStringSubmatchIndex(v[p:])
		if m == nil {
			break
		}
		start, d := p+m[0], p+m[1]-1
		ok := start == 0 || !asciiWord(v[start-1]) // \b, which v[p:] can't see before p
		if ok && other {
			ok = !codeOtherBefore(v[:p+m[2]])
		}
		e := -1
		if ok {
			if pair, single := codeDigits(v, d); pair > 0 {
				e = pair
			} else {
				e = single
			}
		}
		if e < 0 {
			p = start + 1
			continue
		}
		spans = append(spans, [2]int{d, e})
		p = e
	}
	return replaceSpans(s, spans, at)
}

// maskCodesFirst masks each code written first, before "is your … code".
func maskCodesFirst(s string) string {
	v, at := iuView(s)
	var spans [][2]int
	for d := 0; d < len(v); d++ {
		if !asciiDigit(v[d]) || d > 0 && asciiDigit(v[d-1]) {
			continue
		}
		pair, single := codeDigits(v, d)
		for _, e := range []int{pair, single} {
			if e > 0 && codeAfter.MatchString(v[e:]) {
				spans = append(spans, [2]int{d, e})
				d = e - 1
				break
			}
		}
	}
	return replaceSpans(s, spans, at)
}

// codeDigits answers where a code starting at s[d], a digit with none before it, ends: as two groups of 3 or 4
// joined by one separator, and as one run of 4 to 8; -1 when it isn't one.
func codeDigits(s string, d int) (pair, single int) {
	pair, single = -1, -1
	e := digitsEnd(s, d)
	if n := e - d; n >= 3 && n <= 4 {
		if r, w := utf8.DecodeRuneInString(s[e:]); w > 0 && strings.ContainsRune("    -", r) {
			if e2 := digitsEnd(s, e+w); e2-(e+w) >= 3 && e2-(e+w) <= 4 {
				pair = e2
			}
		}
	}
	if n := e - d; n >= 4 && n <= 8 {
		single = e
	}
	return pair, single
}

func digitsEnd(s string, i int) int {
	for i < len(s) && asciiDigit(s[i]) {
		i++
	}
	return i
}

func asciiDigit(c byte) bool { return c >= '0' && c <= '9' }

func asciiWord(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}

// codeOtherBefore says before ends with one of codeOther, a word on its own, and one white space.
func codeOtherBefore(before string) bool {
	r, w := utf8.DecodeLastRuneInString(before)
	if w == 0 || !jsSpace(r) {
		return false
	}
	before = before[:len(before)-w]
	for _, o := range codeOther {
		if n := len(before) - len(o); n >= 0 && strings.EqualFold(before[n:], o) && (n == 0 || !asciiWord(before[n-1])) {
			return true
		}
	}
	return false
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
