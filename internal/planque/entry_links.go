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
	"slices"
	"strings"
	"unicode"
)

// linkLeftOut stands in free text for a link that lets its holder in, so the taf knows one was there and
// never what it was.
const linkLeftOut = "(link left out: anyone who has it could get in)"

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
			if isJWT(name) || holdsEntryLink(name, depth) || holdsADrawnPiece(name) {
				return true
			}
			for _, v := range values {
				if v != "" && (carriesPass(name, v) || isJWT(v) || holdsEntryLink(v, depth) || (!paging(name) && holdsADrawnPiece(v))) {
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
// it: there a long id in the path only names the page. A pass in the link's parameters still takes it out. A host that
// isn't here is closed, so the list only ever lets more through.
var asksWhoYouAre = map[string]bool{"docs.google.com": true, "drive.google.com": true, "github.com": true, "notion.so": true}

var uuid = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// holdsADrawnPiece says a part of an address holds a piece a machine drew at random, long enough to be the pass
// itself (…/reset/9fK2mQ7xZ1pL, a tracked link's, a UUID): twelve letters and digits or more, with three scraps or
// more of one or two among them, each stuck to another kind (9·f·K·2·m·Q), or in one run that goes from letters to
// digits or back three times (JBSW2Y3DPEHPK3PX). A word, a title in an address, a product's name (iPhone15ProMax), a
// date, a number and a short code aren't made that way.
func holdsADrawnPiece(part string) bool {
	if uuid.MatchString(part) {
		return true
	}
	long, scraps := 0, 0
	for _, run := range strings.FieldsFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(run) >= 12 && turns(run) >= 3 {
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

// linkInText finds a link in words, a mail's or a note's, HTML included, with its ":" and "/" as HTML may write them, and
// its "/" written "\/" as JSON may: it ends at a space, a quote or a bracket that isn't the link's.
var linkInText = regexp.MustCompile(`(?i)https?(?::|&colon;|&#0*58;|&#x0*3a;)(?:\\*(?:/|&sol;|&#0*47;|&#x0*2f;)){2}(?:\\+/|[^\s<>"'\x60\\\x{00a0}])+`)

// escapedSlash is a "/" as JSON may write it, once or inside another JSON.
var escapedSlash = regexp.MustCompile(`\\+/`)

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
		if after == "" || after == "?" {
			// It may go on, line after line, after its "?" too: the whole of it is read, and the whole of it goes.
			whole, left := found, rest
			for range 8 {
				m := nextLinePiece.FindStringSubmatchIndex(left)
				if m == nil {
					break
				}
				piece, _ := trimAfter(left[m[2]:m[3]])
				if linkInText.MatchString(piece) {
					break
				}
				// A word opens the next line of the letter, not more of the link, but where "=" says it goes on.
				if !goesOn(piece) && (in || !strings.HasSuffix(whole, "=")) {
					break
				}
				joined := opensToItsHolder(whole+piece) || opensToItsHolder(strings.TrimSuffix(whole, "=")+piece)
				whole, left = strings.TrimSuffix(whole, "=")+piece, left[m[2]+len(piece):]
				if joined {
					in = true
				}
				if in {
					rest, after = left, ""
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
	link = entity.ReplaceAllStringFunc(escapedSlash.ReplaceAllString(link, "/"), html.UnescapeString)
	u, err := url.Parse(link)
	return err != nil || letsIn(u, depth)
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
func cutLinks(s string) (string, bool) {
	out, cut := cutEntryLinks(s)
	out = encodedLines.ReplaceAllStringFunc(out, func(lines string) string {
		body, end := strings.TrimSuffix(lines, "\r"), ""
		if body != lines {
			end = "\r"
		}
		read, found := cutEncoded(body)
		cut = cut || found
		return read + end
	})
	return out, cut
}

// cutEncoded is cutLinks for a text written in base64, as a mail's body may be: read, cut, and written back the same
// way, its lines too. What isn't base64, or isn't text once read (a picture, a file), is left as it came.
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
	// Full fours with no "=" are the same either way: written back with it, any reader takes them.
	if !strings.HasSuffix(packed, "=") && len(packed)%4 != 0 {
		enc = enc.WithPadding(base64.NoPadding)
	}
	text, err := enc.DecodeString(packed)
	if err != nil || !readsAsText(text) {
		return s, false
	}
	out, cut := cutLinks(string(text))
	if !cut {
		return s, false
	}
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
