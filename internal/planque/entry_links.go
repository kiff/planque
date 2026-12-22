package planque

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// linkLeftOut stands in free text for a link that lets its holder in, so the taf knows one was there and
// never what it was.
const linkLeftOut = "(link left out: anyone who has it could get in)"

// credentialParams are the names a link gives the pass it carries, whoever serves it: a signature (Amazon S3's
// X-Amz-Signature, Google Storage's X-Goog-Signature, Azure's sig), a token, a one-time code, a password.
// Compared without case, "-", "_" or ".", the whole name or its end, so reset_token and authToken are tokens
// and "tokenised" isn't.
var credentialParams = []string{"signature", "token", "secret", "password", "passwd", "passcode", "apikey", "accesskey", "authkey", "resourcekey", "jwt", "otp", "sessionid"}

// credentialNames are short names that are a pass only as the whole name.
var credentialNames = map[string]bool{"sig": true, "pwd": true, "pass": true, "pin": true}

// drawnNames name plain things as well (a promotion, a column, a talk): there a pass is drawn at random.
var drawnNames = map[string]bool{"auth": true, "key": true, "ticket": true, "session": true, "sid": true}

// pagingParams name the place a list goes on from: they open nothing without the sign-in the call itself needs.
var pagingParams = map[string]bool{"pagetoken": true, "nextpagetoken": true, "nexttoken": true, "$skiptoken": true, "skiptoken": true,
	"$deltatoken": true, "deltatoken": true, "synctoken": true, "continuationtoken": true}

// letsItsHolderIn says a link carries the pass that opens what's behind it: whoever holds it gets in with no
// sign-in of their own. It's read from the link alone, never from the app, the page or a word around it. A link
// that only names something ("?id=4821", "?promo=SPRING") carries none.
func letsItsHolderIn(u *url.URL) bool { return letsIn(u, 0) }

// linksInside is how deep a link may carry another (a mail filter's, a tracker's): past it, it isn't read, and goes.
const linksInside = 3

func letsIn(u *url.URL, depth int) bool {
	if u.User != nil || depth > linksInside {
		return true
	}
	asks := asksWhoYouAre[strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")]
	// A fragment holds parameters too: OAuth's implicit answer is #access_token=…, a page's own route #/in?token=….
	fragment := u.EscapedFragment()
	_, after, _ := strings.Cut(fragment, "?")
	for _, written := range []string{u.RawQuery, fragment, after} {
		if !strings.Contains(written, "=") {
			continue
		}
		params, err := url.ParseQuery(written)
		// Parameters that can't all be read could hold a pass.
		if err != nil {
			return true
		}
		for name, values := range params {
			for _, v := range values {
				if v != "" && (carriesPass(name, v) || isJWT(v) || holdsEntryLink(v, depth) || (!asks && !paging(name) && holdsADrawnPiece(v))) {
					return true
				}
			}
		}
	}
	for _, piece := range strings.FieldsFunc(u.Path+"/"+u.Fragment, func(r rune) bool { return r == '/' || r == ';' }) {
		if name, v, ok := strings.Cut(piece, "="); ok && v != "" && carriesPass(name, v) {
			return true
		}
		if isJWT(piece) || (!asks && holdsADrawnPiece(piece)) {
			return true
		}
	}
	return false
}

// holdsEntryLink says a parameter's value is itself a link that lets its holder in.
func holdsEntryLink(v string, depth int) bool {
	for _, link := range linkInText.FindAllString(v, -1) {
		if opensAt(link, depth+1) {
			return true
		}
	}
	return false
}

// asksWhoYouAre are the hosts, each read by hand, that ask whoever opens a page to sign in, unless its owner shared
// it: there a long id only names the page, and the taf opens it through the person's own connection, never by its
// address. A pass in the link's parameters still takes it out. A host that isn't here is closed, so the list only
// ever lets more through.
var asksWhoYouAre = map[string]bool{"docs.google.com": true, "drive.google.com": true, "github.com": true, "notion.so": true}

var uuid = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// holdsADrawnPiece says a part of an address holds a piece a machine drew at random, long enough to be the pass
// itself (…/reset/9fK2mQ7xZ1pL, a tracked link's, a UUID): twelve letters and digits or more, with three scraps or
// more of one or two among them, each stuck to another kind (9·f·K·2·m·Q). A word, a title in an address, a
// product's name (iPhone15ProMax), a date, a number and a short code aren't made that way.
func holdsADrawnPiece(part string) bool {
	if uuid.MatchString(part) {
		return true
	}
	long, scraps := 0, 0
	for _, run := range strings.FieldsFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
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

// wordPiece is what a name written with no spaces is made of: a word with its capital, capitals, small letters, or a number.
var wordPiece = regexp.MustCompile(`\p{Lu}?\p{Ll}+|\p{Lu}+|\p{Nd}+|.`)

// plainName is a parameter's name without case or the marks between its words.
func plainName(name string) string {
	return strings.NewReplacer("-", "", "_", "", ".", "", "[", "", "]", "").Replace(strings.ToLower(name))
}

func paging(name string) bool { return pagingParams[plainName(name)] || plainName(name) == "cursor" }

func carriesPass(name, value string) bool {
	n := plainName(name)
	if paging(name) {
		return false
	}
	for _, c := range credentialParams {
		if strings.HasSuffix(n, c) {
			return true
		}
	}
	if credentialNames[n] {
		return true
	}
	return (drawnNames[n] || strings.HasSuffix(n, "code")) && drawnAtRandom(value)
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

// linkInText finds a link in words, a mail's or a note's, HTML included, and with its "/" written "\/" as JSON may: it
// ends at a space, a quote or a bracket that isn't the link's.
var linkInText = regexp.MustCompile(`(?i)https?:(?:\\?/){2}(?:\\/|[^\s<>"'\x60\\\x{00a0}])+`)

// nextLinePiece is what the next line opens with, where a mail broke a long link: at the line's end, or with the "="
// quoted-printable puts there.
var nextLinePiece = regexp.MustCompile(`^\r?\n[ \t]*([^\s<>"'\x60\\\x{00a0}]+)`)

// cutEntryLinks is a text with each link that lets its holder in left out, in words, and whether any was. A text
// that is nothing but such a link is the words alone.
func cutEntryLinks(s string) (string, bool) {
	var out strings.Builder
	cut := false
	for {
		at := linkInText.FindStringIndex(s)
		if at == nil {
			break
		}
		out.WriteString(s[:at[0]])
		found, rest := s[at[0]:at[1]], s[at[1]:]
		link, after := trimAfter(found)
		in := opensToItsHolder(link)
		if after == "" {
			// It may go on, line after line: the whole of it is read, and the whole of it goes.
			whole, left := link, rest
			for range 8 {
				m := nextLinePiece.FindStringSubmatchIndex(left)
				if m == nil {
					break
				}
				piece, _ := trimAfter(left[m[2]:m[3]])
				if linkInText.MatchString(piece) {
					break
				}
				joined := opensToItsHolder(whole+piece) || opensToItsHolder(strings.TrimSuffix(whole, "=")+piece)
				if in && !goesOn(piece) || !in && !joined && !goesOn(piece) {
					break
				}
				whole, left = strings.TrimSuffix(whole, "=")+piece, left[m[2]+len(piece):]
				if joined {
					in = true
				}
				if in {
					rest = left
				}
			}
		}
		if in {
			cut = true
			out.WriteString(linkLeftOut + after)
		} else {
			out.WriteString(found)
		}
		s = rest
	}
	out.WriteString(s)
	return out.String(), cut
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

// opensToItsHolder reads one link as it stands in a text, as a browser would. One that can't be read, and could hold a
// pass, counts as one.
func opensToItsHolder(link string) bool { return opensAt(link, 0) }

func opensAt(link string, depth int) bool {
	if len(link) > longestLink {
		return true
	}
	link = entity.ReplaceAllStringFunc(strings.ReplaceAll(link, `\/`, "/"), html.UnescapeString)
	u, err := url.Parse(link)
	if err != nil {
		return strings.ContainsAny(link, "?#@")
	}
	return letsIn(u, depth)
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

// cutEncoded is cutEntryLinks for a text written in base64, as a mail's body may be: read, cut, and written back the
// same way. What isn't base64, or isn't text once read (a picture, a file), is left as it came.
func cutEncoded(s string) (string, bool) {
	// No link that carries a pass is shorter, once encoded.
	if len(s) < 24 || strings.ContainsAny(s, " :<") {
		return s, false
	}
	packed := strings.NewReplacer("\r", "", "\n", "").Replace(s)
	enc := base64.StdEncoding
	if strings.ContainsAny(packed, "-_") {
		enc = base64.URLEncoding
	}
	if !strings.HasSuffix(packed, "=") {
		enc = enc.WithPadding(base64.NoPadding)
	}
	text, err := enc.DecodeString(packed)
	if err != nil || bytes.ContainsFunc(text, func(r rune) bool { return r < ' ' && r != '\t' && r != '\n' && r != '\r' && r != '\f' }) {
		return s, false
	}
	out, cut := cutEntryLinks(string(text))
	if !cut {
		return s, false
	}
	return enc.EncodeToString([]byte(out)), true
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
