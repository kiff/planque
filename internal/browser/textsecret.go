package browser

import (
	"bytes"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// MaskShown is page text as a taf may read it: MaskSecrets, then MaskText. A
// page's title, its text, a field's value (with the field's label as label), a
// link's or a control's label and an accessibility node's name all go through
// it. Secrets are masked first, so an IBAN's digits are read as an IBAN before
// any stretch of them could read as a card number.
//
// Then, as the owner's Chrome does (mask.js maskText), each labelled value is
// read again on what that left and masked whole unless it's an address or
// already a mask: a value that ran into a masked address
// (api_key: hunter2!https://…?token=%5Bmasked%5D), or a quoted one with more
// after it (password="…"48219375), goes as one.
//
// Last, also as Chrome does: a Bearer token shaped as one, of 16 or more
// characters, or after an Authorization header (maskBearer), and a one-time
// code's digits, read by the words around it (maskCodes).
func MaskShown(s, label string) string {
	out := MaskText(MaskSecrets(s, label))
	if spans := labelledSpans(out); len(spans) > 0 {
		var b strings.Builder
		at := 0
		for _, m := range spans {
			if addressValue(out[m[0]:m[1]]) {
				continue
			}
			b.WriteString(out[at:m[0]])
			b.WriteString(maskedValue)
			at = m[1]
		}
		b.WriteString(out[at:])
		out = b.String()
	}
	return maskCodes(maskBearer(out))
}

// addressValue says a labelled value is an address, or a mask already, and so isn't the secret: an address's
// credential is masked by the address rule, as written ("Reset your password: https://…").
func addressValue(v string) bool {
	l := strings.ToLower(v)
	return v == maskedValue || strings.HasPrefix(v, maskedInAddress) || strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
}

// maskedInAddress is the mask as an address writes it, escaped.
var maskedInAddress = url.PathEscape(maskedValue)

// MaskSecrets is s with each secret in it masked, as the owner's Chrome masks
// it too: kiff/tafs vectors/text-secret-mask.json, vendored byte for byte
// (testdata/text-secret-mask.json). Every rule reads s as secretView folds it
// (a format character or a mark dropped, a fullwidth letter or any decimal
// digit as its ASCII one, any space as a space), so a zero-width space or a
// soft hyphen slipped into a key doesn't hide it; what's masked is the stretch
// of s itself. Always masked, wherever it is:
//   - a private key's PEM block (PGP's too), to its END line, or to the end of
//     s when the text was cut before it;
//   - an address that carries a credential: an http or https one as AnswerURL
//     answers it (user info, or what MaskURL masks), and the user info of any
//     other scheme's (postgres://user:pass@, redis://:pass@). The password runs
//     to the last @ before a space, a quote or <>, so one with / # ? or @ in
//     it, as generated passwords have, is masked whole;
//   - a known key or token prefix (keyPrefix: sk_live_, ghp_, AKIA, sk-ant-,
//     npm_, …) and a JWT;
//   - the value after Bearer, Basic or Token, when it's shaped as a token (a
//     digit, a trailing =, or both cases), so "Basic plan" stays as written;
//   - a labelled value (labelledValue): 4 or more characters, or a quoted
//     value, after a credential name and : or = (password=…, Password: …,
//     client_secret=…), the name alone or ending an env-style one with _
//     between its parts (AWS_SECRET_ACCESS_KEY=…, DB_PASS=…); an address as
//     the value is left to the address rule;
//   - an IBAN that passes its check, down to its last four.
//
// A bare run of 32 or more letters, digits, _ or - that mixes letters and
// digits is masked only near a credential word (credentialWords): in its own
// line, in the line before it, or in label (a field's label). A UUID is never
// masked. A git commit, an order or a tracking number with no credential word
// near it stays as written. A token printed with no credential word near it
// and no shape of its own can't be told from an id, and stays.
func MaskSecrets(s, label string) string {
	if s == "" {
		return s
	}
	v, back := secretView(s)
	// A span of v is kept only where no earlier one is: the shapes are read in the order below. covered marks each
	// kept span's bytes, so checking a match costs its own length, and a long text with many secrets reads in one pass.
	var spans []secretSpan
	var covered []bool
	add := func(from, to int, with string) {
		if covered == nil {
			covered = make([]bool, len(v))
		}
		for i := from; i < to; i++ {
			if covered[i] {
				return
			}
		}
		for i := from; i < to; i++ {
			covered[i] = true
		}
		spans = append(spans, secretSpan{from, to, with})
	}
	for _, m := range pemBlock.FindAllStringIndex(v, -1) {
		add(m[0], m[1], maskedValue)
	}
	// Labelled values, read once; an address after the label isn't the secret.
	var labels [][2]int
	for _, m := range labelledSpans(v) {
		if !addressValue(v[m[0]:m[1]]) {
			labels = append(labels, m)
		}
	}
	next := 0 // the first labelled value that doesn't end before the address: addresses are found in order
	for _, m := range urlInText.FindAllStringIndex(v, -1) {
		u := strings.TrimRight(v[m[0]:m[1]], ".,;:!?)]}")
		if !hasCredentialURL(u) {
			continue
		}
		// A labelled value that runs into this address (api_key: hunter2!https://…?token=…) goes whole, through the
		// address's end: the address's own masking would leave the value before it showing.
		for next < len(labels) && labels[next][1] <= m[0] {
			next++
		}
		if next < len(labels) && labels[next][0] < m[0] {
			l := labels[next]
			add(l[0], max(l[1], m[0]+len(u)), maskedValue)
			continue
		}
		add(m[0], m[0]+len(u), answerAddress(u))
	}
	for _, m := range schemeUserInfo.FindAllStringSubmatchIndex(v, -1) {
		add(m[2], m[3], maskedValue)
	}
	for _, re := range []*regexp.Regexp{keyPrefix, jwtText} {
		for _, m := range re.FindAllStringIndex(v, -1) {
			add(m[0], m[1], maskedValue)
		}
	}
	for _, m := range authValue.FindAllStringSubmatchIndex(v, -1) {
		if tokenShaped(v[m[2]:m[3]]) {
			add(m[2], m[3], maskedValue)
		}
	}
	for _, m := range labels {
		add(m[0], m[1], maskedValue)
	}
	for _, m := range ibanLoose.FindAllStringIndex(v, -1) {
		if from, to, last, ok := ibanIn(v, m[0], m[1]); ok {
			add(from, to, "•••• "+last)
		}
	}
	// A password stated in prose, after a password word in any of the apps' languages (stated.go).
	for _, m := range statedPasswords(v) {
		add(m[0], m[1], maskedValue)
	}
	near := nearWords(v, label)
	for _, m := range textRun.FindAllStringIndex(v, -1) {
		run := v[m[0]:m[1]]
		if pathUUID.MatchString(run) || !strings.ContainsAny(run, "0123456789") ||
			strings.IndexFunc(run, func(r rune) bool { return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' }) < 0 {
			continue
		}
		if near(m[0], m[1]) {
			add(m[0], m[1], maskedValue)
		}
	}
	if len(spans) == 0 {
		return s
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
	var b strings.Builder
	at := 0
	for _, sp := range spans {
		// The span's stretch of s: from its first byte's rune to the end of its last byte's, with whatever v dropped
		// between them (a zero-width space inside a key goes with the key).
		from := back[sp.from]
		last := back[sp.to-1]
		_, size := utf8.DecodeRuneInString(s[last:])
		b.WriteString(s[at:from])
		b.WriteString(sp.with)
		at = last + size
	}
	b.WriteString(s[at:])
	return b.String()
}

// secretView is s as MaskSecrets reads it, and for each of its bytes the offset in s of the rune it came from: a
// format character (Cf: a zero-width space, a soft hyphen, a word joiner, a bidi control) or a mark (M) is dropped; a
// fullwidth letter and any decimal digit (Nd) are their ASCII ones; any space separator (Zs: a no-break space) is a
// space. Line breaks stay, so a line is still a line: U+2028 and U+2029 read as \r and a vertical tab as \f, which
// RE2's \s and the line rules read as the extension's \s and line breaks read the originals (\r, as they, ends a line
// but not a quoted value). It only drops or folds one rune to one, so it's linear in s.
func secretView(s string) (string, []int) {
	var b strings.Builder
	b.Grow(len(s))
	back := make([]int, 0, len(s))
	for i, r := range s {
		switch {
		case r == '\v':
			// A vertical tab is white space to the extension's \s and ends no line: \f reads the same in RE2.
			r = '\f'
		case r < 0x80:
		case r == '\u2028' || r == '\u2029':
			// Unicode's line and paragraph separators end a line and are white space, as \r is, and end no quoted value.
			r = '\r'
		case unicode.Is(unicode.Cf, r) || unicode.Is(unicode.M, r):
			continue
		case r >= 0xFF21 && r <= 0xFF3A:
			r = 'A' + r - 0xFF21
		case r >= 0xFF41 && r <= 0xFF5A:
			r = 'a' + r - 0xFF41
		case unicode.Is(unicode.Zs, r):
			r = ' '
		default:
			if d := digitOf(r); d >= 0 {
				r = '0' + rune(d)
			}
		}
		n, _ := b.WriteRune(r)
		for range n {
			back = append(back, i)
		}
	}
	return b.String(), back
}

type secretSpan struct {
	from, to int
	with     string
}

var (
	// pemBlock is a private key written out (PGP's private key block too), to its END line or to the end of the text.
	pemBlock = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`)
	// jwtText is a JWT: a JSON header in base64url, a payload and a signature, dot-separated.
	jwtText = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*`)
	// authValue is an Authorization header's value as a page shows it: after Bearer, Basic or Token, and any white
	// space, a line break too.
	authValue = regexp.MustCompile(`(?i)\b(?:bearer|basic|token)` + jsSpaceClass + `+([A-Za-z0-9._~+/-]{8,}=*)`)
	// schemeUserInfo is the user info of an address in any scheme (RFC 3986's), with a password: a database's
	// connection string, a cache's, a file server's. The user has no / ? # @ or :, and the password runs to the last @
	// before a space, a quote or <>: a generated one carries / and +, and a page shows it unencoded.
	schemeUserInfo = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://([^\s/?#@"'<>:]*:[^\s"'<>]*)@`)
	// labelledName is a credential's name and the : or = after it, ending the text, as a settings page, a .env file or
	// a connection string shows it; labelledSpans reads the value after it. The name is one of labelWords: alone,
	// ending an env-style name with _ between its parts (an empty part too: .NET's
	// Authentication__Google__ClientSecret, _PASSWORD), or ending a camelCase one (dbPassword, myDBPassword, apiToken,
	// DBPassword, JWTSecret, IDToken: the word's first letter upper case, after letters and digits). Before pin and
	// pwd, that start needs a lower case letter (MaxPin, dbPwd), so SPIN= isn't S and PIN. pass counts only after _
	// (DB_PASS). It starts the text or follows anything but a letter, a digit or _, so spin=, SPIN= or Spin: isn't one.
	labelledName = regexp.MustCompile(labelledNamePattern() + jsSpaceClass + `*[:=]$`)
	// ibanLoose is a stretch that may hold an IBAN: two letters, two digits, then 11 to 30 letters or digits, with a
	// space, dot or dash between any two. ibanIn finds the IBAN in it. Its letters are ASCII's alone, as the
	// extension's /i without u reads them: (?i) would fold ſ into s and the Kelvin sign into k, so a stretch with one
	// inside would run on here, ibanIn would skip it, and an IBAN Chrome shows would be masked.
	ibanLoose = regexp.MustCompile(`\b[A-Za-z]{2}[0-9]{2}(?:[ .-]?[A-Za-z0-9]){11,30}\b`)
	// textRun is a run of 32 or more letters, digits, _ or -, read on secretView, so a format character slipped
	// between them doesn't break it.
	textRun = regexp.MustCompile(`[A-Za-z0-9_-]{32,}`)
)

// labelWords are the credential names labelledName reads, as patterns: a space, _ or - may join a name's words.
var labelWords = []string{"password", "passwd", "pwd", "passcode", "pin", `secret[_ -]?access[_ -]?key`, "secret", `client[_ -]?secret`,
	`secret[_ -]?key`, `private[_ -]?key`, `api[_ -]?key`, `access[_ -]?key`, `access[_ -]?token`, `refresh[_ -]?token`, `auth[_ -]?token`,
	"token", "cookie", `session[_ -]?id`}

// shortLabelWords are the words a camelCase start needs a lower case letter before: in capitals they end other words
// (SPIN, ...).
var shortLabelWords = []string{"pin", "pwd"}

// labelledNamePattern is labelledName's pattern without its : or =, from labelWords: each word alone or after
// env-style parts, or after a camelCase start, where the word's first letter is upper case: any letters and digits,
// or for shortLabelWords, ones with a lower case letter among them.
func labelledNamePattern() string {
	var camel, short []string
	for _, w := range labelWords {
		c := "(?-i:" + strings.ToUpper(w[:1]) + ")" + w[1:]
		if slices.Contains(shortLabelWords, w) {
			short = append(short, c)
		} else {
			camel = append(camel, c)
		}
	}
	return `(?i)(^|[^a-z0-9_])(?:(?:[a-z0-9]*_)*(?:` + strings.Join(labelWords, "|") +
		`|(?-i:[A-Za-z0-9]+)(?:` + strings.Join(camel, "|") + `)|(?-i:[A-Za-z0-9]*[a-z][A-Z0-9]*)(?:` + strings.Join(short, "|") + `))|(?:[a-z0-9]*_)+pass)`
}

// labelStems are pieces every name labelledName reads holds, in lower case: a stretch with none of them isn't read.
var labelStems = []string{"pass", "pwd", "pin", "secret", "key", "token", "cookie", "session"}

// labelledSpans are the labelled values in v: a credential's value after its name and : or = (labelledName), 4 or
// more characters, or a quoted one with its quotes, as one regular expression of the two would find them, left to
// right and never overlapping (labelledValueReference in the tests is that expression, and the tests hold the two
// equal). The name is read only on the stretch before each : or = that a name can be made of (letters, digits, _,
// - and spaces), and only when that stretch holds a stem, so a long text costs one pass, not one long alternation
// tried at every character.
func labelledSpans(v string) [][2]int {
	var spans [][2]int
	pos := 0 // where the last value ended: nothing before it is read again
	for i := pos; i < len(v); {
		k := strings.IndexAny(v[i:], ":=")
		if k < 0 {
			break
		}
		sep := i + k
		i = sep + 1
		if sep < pos {
			continue
		}
		lo, ok := labelStart(v, pos, sep)
		if !ok || !hasLabelStem(v[lo:sep]) || !labelledName.MatchString(v[lo:sep+1]) {
			continue
		}
		if from, to, ok := labelledValueAt(v, sep+1); ok {
			spans = append(spans, [2]int{from, to})
			pos, i = to, to
		}
	}
	return spans
}

// labelStart is where to read a name ending at the : or = at sep from, never before pos: the character before the
// stretch a name and its spaces can be made of, which can't start a name, so the expression's ^ there never lets one
// start; the text's start; or, where the stretch reaches pos, the first space or - in it after pos, since a name
// after pos needs a character before it that isn't a letter, a digit or _. ok is false when there's none.
func labelStart(v string, pos, sep int) (int, bool) {
	j := sep
	for j > pos {
		r, n := utf8.DecodeLastRuneInString(v[:j])
		if !labelRune(r) && !labelGap(r) {
			return j - n, true
		}
		j -= n
	}
	if j == 0 {
		return 0, true
	}
	for k, r := range v[pos:sep] {
		if labelGap(r) {
			return pos + k, true
		}
	}
	return 0, false
}

// labelRune is a character labelledName's name may hold, as (?i) folds: a letter, a digit or _, and the Kelvin sign
// and long s, which fold to k and s.
func labelRune(r rune) bool {
	return r < 0x80 && (r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') || r == '\u212a' || r == '\u017f'
}

// labelGap is a character between a name's words, or between a name and its : or =: a space or - (labelWords), or
// white space (jsSpace).
func labelGap(r rune) bool {
	return r == '-' || jsSpace(r)
}

// jsSpaceClass is the white space JavaScript's \s matches, as a class: the labelled rule reads the text MaskShown
// already masked too, unfolded, as the extension's maskText reads it.
const jsSpaceClass = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

// jsSpace says r is white space as JavaScript's \s reads it (jsSpaceClass).
func jsSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', '\u00a0', '\u1680', '\u2028', '\u2029', '\u202f', '\u205f', '\u3000', '\ufeff':
		return true
	}
	return r >= '\u2000' && r <= '\u200a'
}

// hasLabelStem says whether s, in lower case, holds one of labelStems: the Kelvin sign and long s read as k and s,
// and any other character that isn't ASCII as one no stem holds.
func hasLabelStem(s string) bool {
	var buf [64]byte
	b := buf[:0]
	for _, r := range s {
		switch {
		case r == '\u212a':
			r = 'k'
		case r == '\u017f':
			r = 's'
		case r >= 'A' && r <= 'Z':
			r += 'a' - 'A'
		case r >= 0x80:
			r = 0
		}
		b = append(b, byte(r))
	}
	for _, stem := range labelStems {
		if bytes.Contains(b, []byte(stem)) {
			return true
		}
	}
	return false
}

// labelledValueAt is the value after a name's : or = at at, past any white space (jsSpace): a quoted one of 4 or more
// characters with no newline, its quotes included, or 4 or more characters that aren't white space, a quote, a comma,
// a semicolon or <>. Characters are counted as the extension counts them, in UTF-16 units (an emoji is two).
func labelledValueAt(v string, at int) (from, to int, ok bool) {
	for at < len(v) {
		r, size := utf8.DecodeRuneInString(v[at:])
		if !jsSpace(r) {
			break
		}
		at += size
	}
	if at >= len(v) {
		return 0, 0, false
	}
	if q := v[at]; q == '"' || q == '\'' {
		n := 0
		for j, r := range v[at+1:] {
			switch r {
			case rune(q):
				// Characters glued to the closing quote ("Xy7kq2Lm"48219375) are the value's too, to the next stop.
				return at, valueRunEnd(v, at+1+j+1), n >= 4
			case '\n':
				return 0, 0, false
			}
			n += utf16.RuneLen(r)
		}
		return 0, 0, false
	}
	j := valueRunEnd(v, at)
	n := 0
	for _, r := range v[at:j] {
		n += utf16.RuneLen(r)
	}
	return at, j, n >= 4
}

// valueRunEnd is where an unquoted labelled value starting at at ends: at white space, a quote, , ; or <>.
func valueRunEnd(v string, at int) int {
	for at < len(v) {
		r, size := utf8.DecodeRuneInString(v[at:])
		if jsSpace(r) || strings.ContainsRune("\"',;<>", r) {
			break
		}
		at += size
	}
	return at
}

// answerAddress is an http or https address u that carries a credential as a taf reads it: as AnswerURL answers it,
// its user info removed. A password with / ? # or @ in it (schemeUserInfo reads it to the last @) would be read by
// an address's parser as a path or a host, so the user info is cut here first, and the rest answered.
func answerAddress(u string) string {
	if m := schemeUserInfo.FindStringSubmatchIndex(u); m != nil && m[0] == 0 && strings.ContainsAny(u[m[2]:m[3]], "/?#@") {
		rest := u[:m[2]] + u[m[1]:]
		if !hasCredentialURL(rest) {
			return rest
		}
		u = rest
	}
	if with := AnswerURL(u); with != "" && with != u {
		return with
	}
	return maskedValue
}

// tokenShaped says a Bearer or Basic value reads as a token, not as a word.
func tokenShaped(v string) bool {
	if strings.ContainsAny(v, "0123456789") || strings.HasSuffix(v, "=") {
		return true
	}
	rest := v[1:]
	return strings.ContainsAny(rest, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") && strings.ContainsAny(rest, "abcdefghijklmnopqrstuvwxyz")
}

// ibanIn finds, in s[from:to], the longest IBAN from its start that passes its check and ends where a word ends,
// and answers its byte span and its last four characters, upper case.
func ibanIn(s string, from, to int) (int, int, string, bool) {
	type ch struct {
		r   byte
		end int
	}
	var chars []ch
	for i := from; i < to; i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			chars = append(chars, ch{c, i + 1})
		}
	}
	for n := min(len(chars), 34); n >= 15; n-- {
		end := chars[n-1].end
		if end < len(s) && isAlnum(s[end]) {
			continue
		}
		var id strings.Builder
		for _, c := range chars[:n] {
			id.WriteByte(c.r)
		}
		if ibanValid(id.String()) {
			v := id.String()
			return from, end, v[len(v)-4:], true
		}
	}
	return 0, 0, "", false
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// isLineBreak says r ends a line: LF, CR (alone, or before LF, which then reads as a blank line), or Unicode's line
// and paragraph separators, as mail and pasted text write them. The extension's mask.js reads the same.
func isLineBreak(r rune) bool {
	return r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029'
}

// lineBreakFrom is where the first line break at or after at in s is, and its length in bytes, or len(s) and 0.
func lineBreakFrom(s string, at int) (int, int) {
	for i := at; i < len(s); {
		switch c := s[i]; {
		case c == '\n' || c == '\r':
			return i, 1
		case c == 0xe2 && strings.HasPrefix(s[i:], "\u2028"), c == 0xe2 && strings.HasPrefix(s[i:], "\u2029"):
			return i, 3
		case c < utf8.RuneSelf:
			i++
		default:
			_, size := utf8.DecodeRuneInString(s[i:])
			i += size
		}
	}
	return len(s), 0
}

// nearWords answers, for a run at s[from:to], whether a credential word is near it: in label, in the run's own line,
// or in the last line before it with anything on it. Each line of s is read for words once, however many runs it
// holds, so a long text reads in one pass.
func nearWords(s, label string) func(from, to int) bool {
	inLabel := label != "" && credentialWordIn(label)
	type line struct {
		from, to int
		prev     int // the last line before it with anything on it, or -1
	}
	var lines []line
	prev := -1
	for at := 0; ; {
		end, width := lineBreakFrom(s, at)
		lines = append(lines, line{at, end, prev})
		if strings.TrimSpace(s[at:end]) != "" {
			prev = len(lines) - 1
		}
		if end == len(s) {
			break
		}
		at = end + width
	}
	has := make([]int8, len(lines)) // 0 unread, 1 a word, -1 none
	words := func(i int) bool {
		if i < 0 {
			return false
		}
		if has[i] == 0 {
			has[i] = -1
			if credentialWordIn(s[lines[i].from:lines[i].to]) {
				has[i] = 1
			}
		}
		return has[i] == 1
	}
	return func(from, to int) bool {
		if inLabel {
			return true
		}
		// The run's line: the last line starting at or before it (a run never holds a line break).
		i := sort.Search(len(lines), func(i int) bool { return lines[i].from > from }) - 1
		return words(i) || words(lines[i].prev)
	}
}

// credentialWordIn says one of credentialWords is in s, read folded (foldWords): a word of a script written with
// spaces between words needs a non-letter before it (so "key" is in "API key" and "api_key", not in "monkey"); a word
// of a script written without them (credentialJoined) may be anywhere.
func credentialWordIn(s string) bool {
	f := foldWords(s)
	for _, w := range credentialFolded {
		for i := 0; i+len(w.word) <= len(f); {
			j := strings.Index(f[i:], w.word)
			if j < 0 {
				break
			}
			at := i + j
			if w.joined || at == 0 {
				return true
			}
			r, _ := utf8.DecodeLastRuneInString(f[:at])
			if !unicode.IsLetter(r) {
				return true
			}
			_, size := utf8.DecodeRuneInString(f[at:])
			i = at + size
		}
	}
	return false
}

// foldWords is s lower case, without format characters (Cf) or marks (M), a final sigma as σ: a word written with a
// combining accent (cle + U+0301) reads as its plain form, which credentialWords lists beside the accented one.
func foldWords(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.M, r) {
			return -1
		}
		return sigma(unicode.ToLower(r))
	}, s)
}

type credentialWord struct {
	word   string
	joined bool
}

// credentialFolded is credentialWords folded, each with whether its language writes words without spaces.
var credentialFolded = func() []credentialWord {
	var out []credentialWord
	for lang, words := range credentialWords {
		for _, w := range words {
			out = append(out, credentialWord{foldWords(w), credentialJoined[lang]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].word < out[j].word })
	return out
}()
