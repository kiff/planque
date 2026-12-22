package planque

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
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
var credentialParams = []string{"signature", "token", "secret", "password", "passwd", "passcode", "apikey", "jwt", "otp", "sessionid"}

// credentialNames are short names that are a pass only as the whole name.
var credentialNames = map[string]bool{"sig": true, "pwd": true, "auth": true, "key": true, "code": true, "ticket": true, "session": true, "sid": true}

// pagingParams name the place a list goes on from: they open nothing without the sign-in the call itself needs.
var pagingParams = map[string]bool{"pagetoken": true, "nextpagetoken": true, "nexttoken": true, "$skiptoken": true, "skiptoken": true,
	"$deltatoken": true, "deltatoken": true, "synctoken": true, "continuationtoken": true}

// letsItsHolderIn says a link carries the pass that opens what's behind it: whoever holds it gets in with no
// sign-in of their own. It's read from the link alone, never from the app, the page or a word around it. A link
// that only names something ("?id=4821", "?promo=SPRING") carries none.
func letsItsHolderIn(u *url.URL) bool {
	if u.User != nil {
		return true
	}
	// A fragment holds parameters too: OAuth's implicit answer is #access_token=….
	fragment, _ := url.ParseQuery(strings.TrimLeft(u.Fragment, "/?!"))
	for _, params := range []url.Values{u.Query(), fragment} {
		for name, values := range params {
			for _, v := range values {
				if v != "" && (carriesPass(name, v) || isJWT(v)) {
					return true
				}
			}
		}
	}
	for _, piece := range strings.Split(u.Path, "/") {
		if isJWT(piece) {
			return true
		}
	}
	return false
}

func carriesPass(name, value string) bool {
	n := strings.NewReplacer("-", "", "_", "", ".", "", "[", "", "]", "").Replace(strings.ToLower(name))
	if pagingParams[n] {
		return false
	}
	for _, c := range credentialParams {
		if strings.HasSuffix(n, c) {
			return true
		}
	}
	// "code", "key" and "session" name plain things as well (a promotion, a column, a talk): a pass is drawn at random.
	if n == "sig" || n == "pwd" {
		return true
	}
	return credentialNames[n] && drawnAtRandom(value)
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

// linkInText finds a link in words, a mail's or a note's, HTML included: it ends at a space, a quote or a bracket
// that isn't the link's.
var linkInText = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"'\x60\\\x{00a0}]+`)

// cutEntryLinks is a text with each link that lets its holder in left out, in words, and whether any was. A text
// that is nothing but such a link is the words alone.
func cutEntryLinks(s string) (string, bool) {
	cut := false
	out := linkInText.ReplaceAllStringFunc(s, func(found string) string {
		link, after := trimAfter(found)
		// HTML writes & as &amp; inside an attribute: read as the browser would.
		u, err := url.Parse(strings.ReplaceAll(link, "&amp;", "&"))
		// One that can't be read, and says it holds a pass, isn't passed on unread.
		if (err != nil && strings.ContainsAny(link, "?#@")) || (err == nil && letsItsHolderIn(u)) {
			cut = true
			return linkLeftOut + after
		}
		return found
	})
	return out, cut
}

// trimAfter parts a link from the sentence's own marks after it: a full stop, a comma, a bracket opened before it.
func trimAfter(s string) (link, after string) {
	link = s
	for link != "" {
		last := link[len(link)-1]
		if strings.IndexByte(".,;:!?*", last) >= 0 ||
			(last == ')' && strings.Count(link, "(") < strings.Count(link, ")")) ||
			(last == ']' && strings.Count(link, "[") < strings.Count(link, "]")) {
			link = link[:len(link)-1]
			continue
		}
		break
	}
	return link, s[len(link):]
}

var errTrailing = errors.New("more than one JSON value")

// readAnswer reads an answer's JSON with every number as it was written: a long record number read as a float
// comes back as another record's.
func readAnswer(data []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if d.More() {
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
