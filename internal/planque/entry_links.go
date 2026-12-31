package planque

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// linkLeftOut stands in free text for a link that may let its holder in, so the taf knows one was there and
// never what it was. It says only what planque knows: the link's shape was judged, never what it opens. It says nothing of
// the values around it, which stay as the answer gave them.
const linkLeftOut = holeOpens + " link left out: anyone who has it might get in" + holeCloses

// holeOpens and holeCloses mark planque's words where a link was, in any language: nobody writes these two characters
// together (mathematics has "⟦" alone), so a write that holds them holds the hole.
const holeOpens, holeCloses = "⟦✂", "⟧"

// publishedPasses are the parameters a published format names for the pass a link carries, exactly as it writes them,
// without case. No other name counts: a name is anybody's to choose, in any language, so everywhere else a pass is seen
// by its shape alone.
var publishedPasses = map[string]string{
	"access_token":     "OAuth 2.0, RFC 6749, 4.2.2",
	"code":             "OAuth 2.0, RFC 6749, 4.1.2",
	"id_token":         "OpenID Connect Core 1.0, 3.2.2.5",
	"x-amz-signature":  "Amazon S3, Signature Version 4, query parameters",
	"signature":        "Amazon CloudFront signed URLs, and Amazon S3 Signature Version 2",
	"x-goog-signature": "Google Cloud Storage, V4 signed URLs",
	"sig":              "Azure Storage, shared access signatures",
}

// pagingParams name the place a list goes on from: they open nothing without the sign-in the call itself needs.
var pagingParams = map[string]bool{"pagetoken": true, "nextpagetoken": true, "nexttoken": true, "$skiptoken": true, "skiptoken": true,
	"$deltatoken": true, "deltatoken": true, "synctoken": true, "continuationtoken": true}

// letsItsHolderIn says a link carries the pass that opens what's behind it: whoever holds it gets in with no
// sign-in of their own. It's read from the link alone, never from the app, the page or a word around it. A link
// that only names something ("?id=4821", "?promo=SPRING") carries none.
func letsItsHolderIn(u *url.URL) bool { return letsIn(u, 0, everyPass) }

// linksInside is how deep a link may carry another (a mail filter's, a tracker's): past it, it isn't read, and goes.
const linksInside = 3

// passes is what counts as a pass in a link.
type passes struct {
	// drawn: a piece a machine drew at random. Without it, only a pass a published format says is one counts: a
	// signature, a signed token, OAuth's, a password.
	drawn bool
	// given are the ids the same answer gives beside the link: what the taf holds already is no secret.
	given map[string]bool
	// tells are the ids of the answer and the call (tellsIn), where one in a link counts as its pass and no longer clears it:
	// a link in a field nobody read, since a booking's cancel link is told by the booking's own id.
	tells map[string]bool
}

var everyPass, publishedPass = passes{drawn: true}, passes{}

// secret says a part of a link holds a piece drawn at random that the answer doesn't give as an id.
func (p passes) secret(part string) bool {
	if p.told(part) {
		return true
	}
	return p.drawn && holdsADrawnPiece(part) && !p.gives(part)
}

func (p passes) gives(part string) bool {
	if len(p.given) == 0 {
		return false
	}
	if p.given[idOf(part)] {
		return true
	}
	// An address may write the id in base64, with more beside it (a calendar's event and its owner).
	if text, ok := unpack(part); ok {
		if words := strings.Fields(text); len(words) > 0 && p.given[idOf(words[0])] {
			return true
		}
	}
	// Or after the page's title (Plan-3f2a9c…): then each drawn run is one the answer gives.
	runs := strings.FieldsFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return len(runs) > 1 && !slices.ContainsFunc(runs, func(run string) bool { return holdsADrawnPiece(run) && !p.given[idOf(run)] }) &&
		slices.ContainsFunc(runs, func(run string) bool { return p.given[idOf(run)] })
}

// idOf is an id without the marks that change from a field to an address (a UUID's dashes, base64's "=").
func idOf(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// idsIn are the ids an answer gives: a field that is one piece, with no space, and no address.
func idsIn(v any) map[string]bool {
	ids := map[string]bool{}
	anyText(v, func(s string) bool {
		if len(s) >= 8 && len(s) <= 512 && !strings.ContainsAny(s, " \t\r\n") && !strings.Contains(s, "://") {
			ids[idOf(s)] = true
		}
		return false
	})
	return ids
}

func letsIn(u *url.URL, depth int, count passes) bool {
	if u.User != nil || depth > linksInside {
		return true
	}
	asks := asksWhoYouAre[strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")]
	// A fragment holds parameters too: OAuth's implicit answer is #access_token=…, a page's own route #/in?token=….
	fragment := u.EscapedFragment()
	_, after, _ := strings.Cut(fragment, "?")
	for i, written := range []string{u.RawQuery, fragment, after} {
		// A fragment with no "=" is a place on the page, read with the path below.
		if i > 0 && !strings.Contains(written, "=") {
			continue
		}
		params, err := url.ParseQuery(written)
		// Parameters that can't all be read could hold a pass.
		if err != nil {
			return true
		}
		for name, values := range params {
			// The query can be the pass itself, with nothing beside it: ?9fK2…, or ?9fK2…=1.
			if isJWT(name) || holdsEntryLink(name, depth, count) || count.secret(name) {
				return true
			}
			for _, v := range values {
				if v != "" && (carriesPass(name, v) || isJWT(v) || holdsEntryLink(v, depth, count) || (!paging(name) && count.secret(v))) {
					return true
				}
			}
		}
	}
	for _, piece := range strings.FieldsFunc(u.Path+"/"+u.Fragment, func(r rune) bool { return r == '/' || r == ';' }) {
		if name, v, ok := strings.Cut(piece, "="); ok && v != "" && carriesPass(name, v) {
			return true
		}
		if isJWT(piece) || (!asks && count.secret(piece)) {
			return true
		}
	}
	return false
}

// holdsEntryLink says a parameter's value is itself a link that lets its holder in.
func holdsEntryLink(v string, depth int, count passes) bool {
	for _, link := range linkInText.FindAllString(v, -1) {
		if opensAt(link, depth+1, count) {
			return true
		}
	}
	return false
}

// asksWhoYouAre are the hosts, each read by hand, that ask whoever opens a page to sign in, unless its owner shared
// it: there a long id in the path only names the page. A pass in the link's parameters still takes it out. A host that
// isn't here is closed, so the list only ever lets more through.
var asksWhoYouAre = map[string]bool{"docs.google.com": true, "drive.google.com": true, "github.com": true, "notion.so": true}

var uuid = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// holdsADrawnPiece says a part of an address holds a piece a machine drew at random, long enough to be the pass
// itself (…/reset/9fK2mQ7xZ1pL, a tracked link's, a UUID): twelve letters and digits or more, with three scraps or
// more of one or two among them, each stuck to another kind (9·f·K·2·m·Q), or in one run that goes from letters to
// digits or back three times (JBSW2Y3DPEHPK3PX), or in one of twenty or more in capitals and digits alone, however few
// the digits (allCapitals). A word, a title in an address, a product's name (iPhone15ProMax), a
// date, a number and a short code aren't made that way.
func holdsADrawnPiece(part string) bool {
	if uuid.MatchString(part) {
		return true
	}
	long, scraps := 0, 0
	for _, run := range strings.FieldsFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(run) >= 12 && turns(run) >= 3 || len(run) >= 20 && allCapitals(run) {
			return true
		}
		pieces := wordPiece.FindAllString(run, -1)
		long += len(run)
		if len(pieces) < 2 {
			continue
		}
		for _, p := range pieces {
			if len(p) <= 2 {
				scraps++
			}
		}
	}
	return long >= 12 && scraps >= 3
}

// allCapitals says a run is written in capitals and digits, with a letter among them: base32's alphabet (RFC 4648), and
// the one a private file's link on GitHub is drawn in. Digits are a fifth of it, so some passes hold hardly any.
func allCapitals(run string) bool {
	letter := false
	for _, r := range run {
		if r >= 'A' && r <= 'Z' {
			letter = true
		} else if r < '0' || r > '9' {
			return false
		}
	}
	return letter
}

// turns is how often a run goes from letters to digits, or back.
func turns(run string) int {
	n, was := 0, false
	for i, r := range run {
		is := unicode.IsDigit(r)
		if i > 0 && is != was {
			n++
		}
		was = is
	}
	return n
}

// wordPiece is what a name written with no spaces is made of: a word with its capital, capitals, small letters, or a number.
var wordPiece = regexp.MustCompile(`\p{Lu}?\p{Ll}+|\p{Lu}+|\p{Nd}+|.`)

func paging(name string) bool {
	n := strings.NewReplacer("-", "", "_", "", ".", "").Replace(strings.ToLower(name))
	return n == "cursor" || pagingParams[n]
}

func carriesPass(name, value string) bool {
	n := strings.ToLower(name)
	// OAuth's is always drawn at random; "?code=WELCOME" is a shop's.
	return publishedPasses[n] != "" && (n != "code" || drawnAtRandom(value))
}

// drawnAtRandom says a value reads as one a machine drew: eight characters or more with no space, letters and
// digits both, or six digits or more alone (a one-time code).
func drawnAtRandom(v string) bool {
	letters, digits := 0, 0
	for _, r := range v {
		switch {
		case unicode.IsDigit(r):
			digits++
		case unicode.IsLetter(r):
			letters++
		case unicode.IsSpace(r):
			return false
		}
	}
	return (digits >= 6 && letters == 0) || (letters+digits >= 8 && digits > 0 && letters > 0)
}

// isJWT says a piece is a signed token (RFC 7519): three parts, the first one a JSON object that names its algorithm.
func isJWT(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	head, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[0], "="))
	if err != nil {
		return false
	}
	var h struct {
		Alg string `json:"alg"`
	}
	return json.Unmarshal(head, &h) == nil && h.Alg != ""
}

// linkInText finds a link in words, a mail's or a note's, and with its "/" written "\/" as JSON may: it ends at a space,
// a quote or a bracket that isn't the link's. A tab or a line's end before its address is dropped, as browsers do.
var linkInText = regexp.MustCompile(`(?i)h[\t\r\n]*t[\t\r\n]*t[\t\r\n]*p[\t\r\n]*(?:s[\t\r\n]*)?:(?:[\t\r\n]*\\*/){2}(?:\\+/|[^\s<>"'\x60\\\x{00a0}])+`)

// dropped are the characters a browser takes out of an address.
var dropped = strings.NewReplacer("\t", "", "\r", "", "\n", "")

// escapedSlash is a "/" as JSON may write it, once or inside another JSON.
var escapedSlash = regexp.MustCompile(`\\+/`)

// nextLinePiece is what the next line opens with, where a mail broke a long link: at the line's end, or with the "="
// quoted-printable puts there.
var nextLinePiece = regexp.MustCompile(`^\r?\n[ \t]*([^\s<>"'\x60\\\x{00a0}]+)`)

// cutEntryLinks is a text with each link that lets its holder in left out, in words, and whether any was. A text
// that is nothing but such a link is the words alone. Every way a mail may write a character is undone before a link is
// looked for: quoted-printable's (RFC 2045), its lines joined again wherever they were broken, then HTML's. It's read as
// it's written too, since what undoes one text can hide a link in another. Only the link is taken out of what was written.
func cutEntryLinks(s string) (string, bool) { return everyPass.cut(s) }

// cut is cutEntryLinks for the passes that count here.
func (p passes) cut(s string) (string, bool) {
	cut := false
	// Each reading starts from the text as the one before left it.
	for _, read := range []func(string) decoded{
		func(s string) decoded {
			if quoted := decode(s, quotedPrintable, unquote); len(quoted.steps) > 0 {
				return quoted.decode(characterCode, html.UnescapeString)
			}
			return plain(s)
		},
		func(s string) decoded { return decode(s, quotedPrintable, unquote) },
		func(s string) decoded { return decode(s, characterCode, html.UnescapeString) },
	} {
		// Nothing was in code: it's the last reading, as it's written.
		if shown := read(s); len(shown.steps) > 0 {
			out, more := leaveOut(s, shown.links(p))
			s, cut = out, cut || more
		}
	}
	out, more := leaveOut(s, entryLinks(s, p))
	return out, cut || more
}

// span is a part of a text.
type span struct{ from, to int }

func leaveOut(s string, spans []span) (string, bool) {
	if len(spans) == 0 {
		return s, false
	}
	var out strings.Builder
	at := 0
	for _, p := range spans {
		// Two links written inside one character's code are one.
		if p.from < at {
			at = max(at, p.to)
			continue
		}
		out.WriteString(s[at:p.from])
		out.WriteString(linkLeftOut)
		at = p.to
	}
	out.WriteString(s[at:])
	return out.String(), true
}

// entryLinks are the links in a text that let their holder in, in order.
func entryLinks(s string, count passes) []span {
	var spans []span
	for pos := 0; ; {
		at := linkInText.FindStringIndex(s[pos:])
		if at == nil {
			return spans
		}
		start, rest := pos+at[0], pos+at[1]
		found := s[start:rest]
		link, after := trimAfter(found)
		in, end := opensAt(link, 0, count), start+len(link)
		if after == "" || after == "?" {
			// It may go on, line after line, after its "?" too: the whole of it is read, and the whole of it goes.
			whole, left := found, rest
			for range 8 {
				m := nextLinePiece.FindStringSubmatchIndex(s[left:])
				if m == nil {
					break
				}
				piece, _ := trimAfter(s[left+m[2] : left+m[3]])
				if linkInText.MatchString(piece) {
					break
				}
				// A word opens the next line of the letter, not more of the link, but where "=" says it goes on.
				if !goesOn(piece) && (in || !strings.HasSuffix(whole, "=")) {
					break
				}
				joined := opensAt(whole+piece, 0, count) || opensAt(strings.TrimSuffix(whole, "=")+piece, 0, count)
				whole, left = strings.TrimSuffix(whole, "=")+piece, left+m[2]+len(piece)
				if in = in || joined; in {
					rest, end = left, left
				}
			}
		}
		if in {
			spans = append(spans, span{start, end})
		}
		pos = rest
	}
}

// decoded is a text with what was written in code undone, and where each part of it was written, one step at a time.
type decoded struct {
	text  string
	steps [][]coded
}

// coded is what stood in code: where it's shown, and where it was in the text before.
type coded struct{ shown, before span }

func plain(s string) decoded { return decoded{text: s} }

// characterCode is a character as HTML may write it, with its ";" or, as browsers take it, without.
var characterCode = regexp.MustCompile(`&(?:#[0-9]+|#[xX][0-9a-fA-F]+|[a-zA-Z][a-zA-Z0-9]*);?`)

// quotedPrintable is a mark an address may hold as quoted-printable writes it (=3D, =2E), or the "=" that ends a line it
// broke. A letter or a digit is never written so, and "?x=12" is a page's.
var quotedPrintable = regexp.MustCompile(`=(?:\r?\n|2[1-9A-F]|3[A-F]|40|5[B-F]|7[B-E])`)

func unquote(code string) string {
	b, err := hex.DecodeString(code[1:])
	if err != nil {
		return ""
	}
	return string(b)
}

// links are the links in it that let their holder in, where they were written.
func (d decoded) links(count passes) []span {
	spans := entryLinks(d.text, count)
	for i := range spans {
		spans[i] = span{d.written(spans[i].from, false), d.written(spans[i].to, true)}
	}
	return spans
}

func decode(s string, code *regexp.Regexp, undo func(string) string) decoded {
	return plain(s).decode(code, undo)
}

// decode undoes one more way of writing.
func (d decoded) decode(code *regexp.Regexp, undo func(string) string) decoded {
	var out strings.Builder
	var step []coded
	at := 0
	for _, m := range code.FindAllStringIndex(d.text, -1) {
		shown := undo(d.text[m[0]:m[1]])
		if shown == d.text[m[0]:m[1]] {
			continue
		}
		out.WriteString(d.text[at:m[0]])
		from := out.Len()
		out.WriteString(shown)
		step = append(step, coded{span{from, out.Len()}, span{m[0], m[1]}})
		at = m[1]
	}
	if step == nil {
		return d
	}
	out.WriteString(d.text[at:])
	return decoded{out.String(), append(slices.Clone(d.steps), step)}
}

// written is where the place `at` of the text was written: a code's own end where `end` asks for it, so none is ever cut
// in two.
func (d decoded) written(at int, end bool) int {
	for _, step := range slices.Backward(d.steps) {
		// The last code shown before the place, or around it.
		i := sort.Search(len(step), func(i int) bool { return step[i].shown.from >= at }) - 1
		switch {
		case i < 0:
		case at >= step[i].shown.to:
			at += step[i].before.to - step[i].shown.to
		case end:
			at = step[i].before.to
		default:
			at = step[i].before.from
		}
	}
	return at
}

// goesOn says a line opens with more of a link and not with a word: letters and digits mixed, or a parameter's marks.
func goesOn(piece string) bool {
	if strings.ContainsAny(piece, "=&%") {
		return true
	}
	return len(piece) >= 6 && strings.IndexFunc(piece, unicode.IsDigit) >= 0 && strings.IndexFunc(piece, unicode.IsLetter) >= 0
}

// longestLink is far past any page's address: a longer one isn't read, and goes.
const longestLink = 16 << 10

// entity is a character as HTML may write it inside an attribute (&amp;, &#61;).
var entity = regexp.MustCompile(`&(?:#[0-9]+|#[xX][0-9a-fA-F]+|[a-zA-Z]+[0-9]*);`)

// opensAt reads one link as it stands in a text, as a browser would. One that can't be read, and could hold a
// pass, counts as one.
func opensAt(link string, depth int, count passes) bool {
	if len(link) > longestLink {
		return true
	}
	link = entity.ReplaceAllStringFunc(escapedSlash.ReplaceAllString(dropped.Replace(link), "/"), html.UnescapeString)
	u, err := url.Parse(link)
	return err != nil || letsIn(u, depth, count)
}

// trimAfter parts a link from the sentence's own marks after it: a full stop, a comma, a bracket opened before it.
func trimAfter(s string) (link, after string) {
	end := len(s)
	round := strings.Count(s, ")") - strings.Count(s, "(")
	square := strings.Count(s, "]") - strings.Count(s, "[")
	for ; end > 0; end-- {
		switch s[end-1] {
		case '.', ',', ';', ':', '!', '?', '*':
			continue
		case ')':
			if round > 0 {
				round--
				continue
			}
		case ']':
			if square > 0 {
				square--
				continue
			}
		}
		break
	}
	return s[:end], s[end:]
}

// encodedLines are whole lines of base64, as a mail's own source holds a part of it (RFC 2045).
var encodedLines = regexp.MustCompile(`(?m)^(?:[A-Za-z0-9+/]{24,}\r?\n)*[A-Za-z0-9+/]{4,}={0,2}\r?$`)

// cutLinks is cutEntryLinks for a text that may hold a mail as it was sent: the parts of it in base64 are read too.
func cutLinks(s string) (string, bool) { return cutLinksAt(s, 0, everyPass) }

func cutLinksAt(s string, depth int, count passes) (string, bool) {
	out, cut := count.cut(s)
	out = encodedLines.ReplaceAllStringFunc(out, func(lines string) string {
		body, end := strings.TrimSuffix(lines, "\r"), ""
		if body != lines {
			end = "\r"
		}
		read, found := cutEncodedAt(body, depth, count)
		cut = cut || found
		return read + end
	})
	return out, cut
}

// cutEncoded is cutLinks for a text written in base64, as a mail's body may be: read, cut, and written back the same
// way, its lines too. What isn't base64, or isn't text once read (a picture, a file), is left as it came.
func cutEncoded(s string) (string, bool) { return cutEncodedAt(s, 0, everyPass) }

// layersRead is how often a text may be encoded again inside itself: a raw mail's part is two. Past it, the text isn't
// read, and goes whole.
const layersRead = 3

func cutEncodedAt(s string, depth int, count passes) (string, bool) {
	text, ok := unpack(s)
	if !ok {
		return s, false
	}
	if depth >= layersRead {
		return linkLeftOut, true
	}
	out, cut := cutLinksAt(text, depth+1, count)
	if !cut {
		return s, false
	}
	_, enc := packing(s)
	out = enc.EncodeToString([]byte(out))
	if !strings.Contains(s, "\n") {
		return out, true
	}
	end := "\n"
	if strings.Contains(s, "\r\n") {
		end = "\r\n"
	}
	var lines []string
	for line := range slices.Chunk([]byte(out), 76) {
		lines = append(lines, string(line))
	}
	return strings.Join(lines, end), true
}

// packing is a base64 text on one line, and how it's written.
func packing(s string) (string, *base64.Encoding) {
	packed := strings.NewReplacer("\r", "", "\n", "").Replace(s)
	enc := base64.StdEncoding
	if strings.ContainsAny(packed, "-_") {
		enc = base64.URLEncoding
	}
	// Full fours with no "=" are the same either way: written back with it, any reader takes them.
	if !strings.HasSuffix(packed, "=") && len(packed)%4 != 0 {
		enc = enc.WithPadding(base64.NoPadding)
	}
	return packed, enc
}

// unpack reads a text written in base64. Not ok for what isn't, or isn't text once read (a picture, a file).
func unpack(s string) (string, bool) {
	// No link that carries a pass is shorter, once encoded.
	if len(s) < 24 || strings.ContainsAny(s, " :<") {
		return "", false
	}
	packed, enc := packing(s)
	text, err := enc.DecodeString(packed)
	return string(text), err == nil && readsAsText(text)
}

// readsAsText says bytes are a letter and not a picture or a file: none is zero, and few are a machine's own.
func readsAsText(b []byte) bool {
	odd := 0
	for _, c := range b {
		if c == 0 {
			return false
		}
		if c < ' ' && c != '\t' && c != '\n' && c != '\r' {
			odd++
		}
	}
	return odd*50 <= len(b)
}

// cutAlone is a link alone in a field, left out when it holds one of the passes that count there.
func cutAlone(s string, count passes) (string, bool) {
	if opensAt(strings.TrimSpace(s), 0, count) {
		return linkLeftOut, true
	}
	return s, false
}

// withoutEntryLinks is a vendor's words about a call with such links left out.
func withoutEntryLinks(s string) string {
	s, _ = cutLinks(s)
	return s
}

// aLinkAlone says a field holds one address and nothing else.
func aLinkAlone(s string) bool {
	t := strings.TrimSpace(s)
	return t != "" && linkInText.FindString(t) == t
}

// holdsTheHole says a call's arguments hold the words planque put where a link was, however they're written: written
// back, they would stand for the person's link for good.
func holdsTheHole(args json.RawMessage) bool {
	v, err := readAnswer(args)
	return err == nil && anyText(v, func(s string) bool { return hasHole(s, 0) })
}

// holeIn is holdsTheHole, with the argument that holds it.
func holeIn(args json.RawMessage) (holds bool, argument string) {
	if !holdsTheHole(args) {
		return false, ""
	}
	var each map[string]json.RawMessage
	_ = json.Unmarshal(args, &each)
	for _, name := range slices.Sorted(maps.Keys(each)) {
		if holdsTheHole(each[name]) {
			return true, name
		}
	}
	return true, ""
}

func hasHole(s string, depth int) bool {
	// As it's written; then as a whole mail is sent (quoted-printable), a JSON held in a text, a page, an address.
	t := everyQuoted.ReplaceAllStringFunc(s, unquote)
	t = everyPercent.ReplaceAllStringFunc(t, unquote)
	t = jsonCode.ReplaceAllStringFunc(t, func(code string) string {
		n, _ := strconv.ParseUint(code[len(code)-4:], 16, 16)
		return string(rune(n))
	})
	if hole.MatchString(s) || hole.MatchString(html.UnescapeString(t)) {
		return true
	}
	if depth >= layersRead {
		return false
	}
	if text, ok := unpack(s); ok && hasHole(text, depth+1) {
		return true
	}
	return slices.ContainsFunc(encodedLines.FindAllString(s, -1), func(lines string) bool {
		text, ok := unpack(strings.TrimSuffix(lines, "\r"))
		return ok && hasHole(text, depth+1)
	})
}

// hole is the mark, with whatever space or unseen character came between its two signs since.
var hole = regexp.MustCompile("⟦[\\s\\p{Z}\\p{Cf}\\x{fe0f}]*✂")

// everyQuoted is all quoted-printable may write, everyPercent all an address may, and jsonCode a character as JSON may, once or inside another JSON.
var (
	everyQuoted  = regexp.MustCompile(`=(?:\r?\n|[0-9A-Fa-f]{2})`)
	everyPercent = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)
	jsonCode     = regexp.MustCompile(`\\+u[0-9a-fA-F]{4}`)
)

// anyText says `is` holds for a text in v, at any depth, or in a field's name.
func anyText(v any, is func(string) bool) bool {
	switch x := v.(type) {
	case string:
		return is(x)
	case []any:
		return slices.ContainsFunc(x, func(e any) bool { return anyText(e, is) })
	case map[string]any:
		for k, e := range x {
			if is(k) || anyText(e, is) {
				return true
			}
		}
	}
	return false
}

var errTrailing = errors.New("more than one JSON value, or something after it")

// readAnswer reads an answer's JSON with every number as it was written: a long record number read as a float
// comes back as another record's.
func readAnswer(data []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	// Anything at all after it, a stray bracket too, is something this didn't read.
	if _, err := d.Token(); err != io.EOF {
		return nil, errTrailing
	}
	return v, nil
}

// writeAnswer writes it back with "&" and "<" as they were.
func writeAnswer(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
