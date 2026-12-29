package browser

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// The structured read (0.2.27): a page as a tree of what a screen reader
// finds, each node its role and accessible name, the same in the owner's
// Chrome and the hosted browser (tafs docs/chrome.md, "The structured
// read"; the shared vector testdata/browser-read.json).

// Node is one element of a structured read, exactly these keys: a node
// with any other is dropped whole when the read is decoded (DecodeTree), so
// a value can never arrive under a new name.
type Node struct {
	Ref      string `json:"ref"`
	Role     string `json:"role"`
	Name     string `json:"name"`
	URL      string `json:"url,omitempty"`
	Children []Node `json:"children,omitempty"`
	// Act is set only on a node a view act may target: one of the ViewKinds.
	Act string `json:"act,omitempty"`
}

// The view act kinds, as a node's act and a view step's kind.
const (
	ViewLink   = "link"
	ViewSelect = "select"
	ViewCheck  = "check"
	ViewPage   = "page"
)

// The view acts' refusals, as both readers name them.
const (
	CodeNotAView   = "not_a_view"
	CodeRefusedWrd = "refused_word"
	CodeOffSite    = "off_site"
	CodeSentData   = "sent_data"
	CodeFormKind   = "form_kind"
	// CodeConnectionHeld: the act needed a new connection while the hosted
	// browser held new ones (a view act's fence), so it didn't run; a link's
	// address is opened with an open instead.
	CodeConnectionHeld = "connection_held"
)

// Limits a decoded read holds whatever a reader sent: the deepest nesting
// and the most nodes kept (a subtree read gives up to 1,000 elements, and
// text runs are nodes too), and the longest name and address.
const (
	treeMaxDepth = 64
	treeMaxNodes = 4000
	nameMax      = 300
	urlMax       = 2048
)

// fieldRoles are the roles that give a label and never a value: no
// children, whatever a reader sent.
var fieldRoles = map[string]bool{"textbox": true, "searchbox": true, "combobox": true, "spinbutton": true, "slider": true}

// DecodeTree reads a structured read's tree strictly: a node with any key
// but Node's, or a key of the wrong type, is dropped with what's under it;
// an act that isn't a view kind, or on a text node, is dropped; a field's
// children are dropped (a combobox keeps its option children, nothing
// else); a URL that isn't https is dropped. Every name and URL is masked
// again (MaskText, MaskURL), whatever the reader did. It refuses only what
// isn't a JSON array.
func DecodeTree(raw json.RawMessage) ([]Node, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	n := 0
	return decodeNodes(items, 0, &n), nil
}

func decodeNodes(items []json.RawMessage, depth int, count *int) []Node {
	if depth >= treeMaxDepth {
		return nil
	}
	var out []Node
	for _, item := range items {
		if *count >= treeMaxNodes {
			break
		}
		node, ok := decodeNode(item, depth, count)
		if ok {
			out = append(out, node)
		}
	}
	return out
}

func decodeNode(raw json.RawMessage, depth int, count *int) (Node, bool) {
	var node struct {
		Ref      string            `json:"ref"`
		Role     string            `json:"role"`
		Name     string            `json:"name"`
		URL      string            `json:"url"`
		Children []json.RawMessage `json:"children"`
		Act      string            `json:"act"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&node); err != nil || d.More() {
		return Node{}, false
	}
	if node.Ref == "" || node.Role == "" || len(node.Ref) > 200 || len(node.Role) > 40 {
		return Node{}, false
	}
	*count++
	out := Node{Ref: node.Ref, Role: node.Role, Name: MaskShown(cut(node.Name, nameMax), "")}
	if node.URL != "" && len(node.URL) <= urlMax {
		out.URL = MaskURL(node.URL)
	}
	switch node.Act {
	case ViewLink, ViewSelect, ViewCheck, ViewPage:
		if node.Role != "text" {
			out.Act = node.Act
		}
	}
	children := decodeNodes(node.Children, depth+1, count)
	switch {
	case node.Role == "combobox" || node.Role == "listbox":
		// A select's options, and nothing else: names only.
		for _, c := range children {
			if c.Role == "option" {
				out.Children = append(out.Children, Node{Ref: c.Ref, Role: "option", Name: c.Name})
			}
		}
	case fieldRoles[node.Role]:
		// A field has no children: no text of a textarea or an editable.
	default:
		out.Children = children
	}
	return out, true
}

// cut is s at most n characters, on a character's edge.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// maskedValue stands for a masked URL parameter's value, as the extension
// writes it.
const maskedValue = "[masked]"

// credentialParams are the URL parameters whose values MaskURL removes: the
// extension's list (chrome/src/mask.js).
var credentialParams = regexp.MustCompile(`(?i)^(token|access_token|id_token|refresh_token|auth|authorization|code|state|signature|sig|key|api_key|apikey|password|pass|passcode|pwd|pw|pin|secret|session|sessionid|sid|otp|x-amz-signature|x-amz-credential|x-goog-signature)$`)

// credentialInName is a parameter whose name carries a credential word anywhere in it (reset_token, jwt, x_api_key,
// client_secret, code_verifier, SAMLResponse), beside the exact names above: the extension's mask.js matches the same.
var credentialInName = regexp.MustCompile(`(?i)((?:^|[_-])key(?:$|[_-])|magic|bearer|refresh|hmac|hash|token|secret|passw(or)?d|jwt|api[_-]?key|auth[_-]?(key|code)|private[_-]?key|verifier|ticket|saml|credential|nonce|login[_-]?hash|signature|session|otp)`)

// credentialInFragment is a sign-in's token or code among a fragment's parameters (maskFragmentPairs).
var credentialInFragment = regexp.MustCompile(`(?i)(access_token|id_token|token|code)=`)

// signInFragment is a parameter that brings somebody's sign-in back in a fragment: any token, or a code by that name
// alone (an area_code or a zip-code is a place's). What stands beside it may be the session itself, under any name.
var signInFragment = regexp.MustCompile(`(?i)(token|auth[a-z]*[_-]?code|(?:^|[^a-z0-9_-])code)=`)

// bringsSignIn: frag, as written or as read, holds one.
func bringsSignIn(frag string) bool {
	plain, err := url.PathUnescape(frag)
	return signInFragment.MatchString(frag) || err == nil && signInFragment.MatchString(plain)
}

// MaskURL is a link's address with any user info removed, each credential
// parameter's value masked, in the query and in a fragment that holds
// parameters (`#/reset?key=…`, `#state=…`, `#access_token=…`), and a plain fragment's pieces that read as keys masked
// (`#<key>`, `#!<id>!<key>`); "" when it isn't https. The extension's maskURL answers the same,
// case for case (testdata/url-mask.json, a copy of kiff/tafs's
// vectors/url-mask.json), but for a host that isn't ASCII, which the
// browser writes in punycode: masked the same, written differently.
func MaskURL(raw string) string { return maskURL(raw, nil) }

// asSent is what an address that a taf sent holds: its path whole, and the pairs of its query and of what stands after
// its #, as it wrote them.
type asSent struct {
	path        string
	query, frag map[string]bool
}

// sentAddress reads sent for the page at raw: nil where the two aren't one address, up to the query.
func sentAddress(raw, sent string) *asSent {
	at := func(address string) (u *url.URL, frag string) {
		base, frag, _ := strings.Cut(address, "#")
		u, err := url.Parse(base)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Opaque != "" {
			return nil, ""
		}
		return u, frag
	}
	page, _ := at(raw)
	mine, frag := at(sent)
	if page == nil || mine == nil || !strings.EqualFold(page.Hostname(), mine.Hostname()) || httpsPort(page) != httpsPort(mine) || rootPath(page) != rootPath(mine) {
		return nil
	}
	pairs := func(raw string) map[string]bool {
		held := map[string]bool{}
		for _, pair := range strings.FieldsFunc(raw, func(r rune) bool { return r == '&' || r == ';' }) {
			held[pair] = true
		}
		return held
	}
	route, query, _ := strings.Cut(frag, "?")
	own := &asSent{path: rootPath(mine), query: pairs(mine.RawQuery), frag: pairs(query)}
	for pair := range pairs(route) {
		own.frag[pair] = true
	}
	return own
}

// HiddenPairs are the pairs of an https address, in its query and after its #, whose value MaskURL hides by the pair's
// name alone, or beside a sign-in's token or code, as they stand there. One whose value has a key's own shape isn't among them: it's hidden whoever wrote it.
func HiddenPairs(raw string) []string {
	base, frag, _ := strings.Cut(raw, "#")
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil
	}
	var out []string
	add := func(raw string, mask func(string, map[string]bool) string) {
		for _, pair := range strings.FieldsFunc(raw, func(r rune) bool { return r == '&' || r == ';' }) {
			if _, value, _ := strings.Cut(pair, "="); value != "" && mask(pair, nil) != pair && !keyShaped(value) {
				out = append(out, pair)
			}
		}
	}
	add(u.RawQuery, maskQuery)
	pairs := func(raw string, own map[string]bool) string { return maskFragmentPairs(raw, own, bringsSignIn(frag)) }
	route, query, _ := strings.Cut(frag, "?")
	if strings.Contains(route, "=") && !fragmentWholeKey(route) {
		add(route, pairs)
	}
	add(query, pairs)
	return out
}

// keyShaped: value reads as a key by itself, whatever its name.
func keyShaped(value string) bool {
	plain, err := url.QueryUnescape(value)
	return err != nil || !utf8.ValidString(plain) || fragmentKey(value) || fragmentWholeKey(value) || holdsCredential(value)
}

// withWrote is own with the pairs that the page wrote into its address itself (Page.Wrote), of those that HiddenPairs
// has there.
func (own *asSent) withWrote(raw string, wrote []string) *asSent {
	if len(wrote) == 0 {
		return own
	}
	out := &asSent{query: map[string]bool{}, frag: map[string]bool{}}
	if own != nil {
		out.path = own.path
		maps.Copy(out.query, own.query)
		maps.Copy(out.frag, own.frag)
	}
	for _, pair := range HiddenPairs(raw) {
		if slices.Contains(wrote, pair) {
			out.query[pair], out.frag[pair] = true, true
		}
	}
	return out
}

// rootPath is an address's path as a browser writes it.
func rootPath(u *url.URL) string {
	if path := dotSegments(u.EscapedPath()); path != "" {
		return path
	}
	return "/"
}

func httpsPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	return "443"
}

// maskURL is MaskURL, but for what the taf itself sent at that same address (own): it knows that value, and what the
// page changed, or wrote beside it, is masked as any other.
func maskURL(raw string, own *asSent) string {
	if own == nil {
		own = &asSent{}
	}
	base, frag, hasFrag := strings.Cut(raw, "#")
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	u.User = nil
	// The address written as a browser writes it (WHATWG URL), so the two masks answer the same address: an ASCII host
	// in lower case, an empty path as "/", and dot segments (also written %2e) resolved. A host that isn't ASCII is
	// written as net/url writes it; the browser's punycode needs a library planque doesn't take.
	if isASCII(u.Host) {
		u.Host = strings.ToLower(u.Host)
	}
	// https's own port is never written, nor an empty one.
	if port := u.Port(); port == "443" || (port == "" && strings.HasSuffix(u.Host, ":")) {
		u.Host = strings.TrimSuffix(strings.TrimSuffix(u.Host, port), ":")
	}
	// Then each path segment that reads as a key, and each credential matrix parameter, masked (maskPath), in a path
	// that isn't the one the taf sent.
	if u.Opaque == "" {
		raw := own.path
		if raw == "" {
			raw = maskPath(dotSegments(u.EscapedPath()))
		}
		if raw != u.EscapedPath() || u.Path == "" {
			u.Path, _ = url.PathUnescape(raw)
			u.RawPath = raw
		}
	}
	if u.RawQuery != "" {
		u.RawQuery = maskQuery(u.RawQuery, own.query)
	}
	out := u.String()
	if hasFrag && frag != "" {
		out += "#" + maskFragment(frag, own.frag)
	}
	return out
}

// maskFragment is what stands after an address's #, read value by value as the rest of the address is: a route
// (#/reset/<key>, #!/reset/<key>) as a path, parameters (#state=…, and after a ? of its own) as a query, and a plain
// piece that reads as a key (a file share's #<key>, #!<id>!<key>) masked whole, so #reviews and #area_type=offices stay.
// A sign-in's token or code comes back here more than in a query, so a name that only ends in one is hidden too, and
// beside the token or the code itself every value is (bringsSignIn).
func maskFragment(frag string, own map[string]bool) string {
	all := bringsSignIn(frag)
	route, query, routed := strings.Cut(frag, "?")
	switch {
	case own[route]:
	case fragmentWholeKey(route):
		// A whole key comes first: its = padding or a / in it would otherwise send it down the parameter or route path.
		route = url.PathEscape(maskedValue)
	case strings.Contains(route, "="):
		route = maskFragmentPairs(route, own, all)
	default:
		route = maskPlace(route)
	}
	if routed {
		route += "?" + maskFragmentPairs(query, own, all)
	}
	return route
}

// maskFragmentPairs is maskQuery on a fragment's parameters, where a name can stand at a route's end (#/cb/code=…), a
// piece with no value can be a route, and each pair with a token or a code in it has its value masked. With all, each
// value is masked whatever its name, and so is a piece with no name that isn't a route.
func maskFragmentPairs(raw string, own map[string]bool, all bool) string {
	var b strings.Builder
	for raw != "" {
		pair, sep := raw, ""
		if end := strings.IndexAny(raw, "&;"); end >= 0 {
			pair, sep = raw[:end], raw[end:end+1]
		}
		raw = raw[len(pair)+len(sep):]
		if own[pair] {
			b.WriteString(pair + sep)
			continue
		}
		masked := maskQuery(pair, nil)
		name, value, valued := strings.Cut(pair, "=")
		if all && !valued && pair != "" && !strings.Contains(pair, "/") {
			b.WriteString(url.QueryEscape(maskedValue) + sep)
			continue
		}
		if credentialInFragment.MatchString(pair) || all && value != "" {
			masked = name + "=" + url.QueryEscape(maskedValue)
		}
		name, value, valued = strings.Cut(masked, "=")
		b.WriteString(maskPlace(name))
		if valued {
			b.WriteString("=" + value)
		}
		b.WriteString(sep)
	}
	return b.String()
}

// maskPlace is a fragment's piece that holds no value: a path where it has a /, and else each part between ! or &.
func maskPlace(piece string) string {
	if strings.Contains(piece, "/") {
		if bang, ok := strings.CutPrefix(piece, "!"); ok {
			return "!" + maskPath(bang)
		}
		return maskPath(piece)
	}
	var b strings.Builder
	start := 0
	for i := 0; i <= len(piece); i++ {
		if i < len(piece) && piece[i] != '!' && piece[i] != '&' {
			continue
		}
		if p := piece[start:i]; fragmentKey(p) {
			b.WriteString(url.PathEscape(maskedValue))
		} else {
			b.WriteString(p)
		}
		if i < len(piece) {
			b.WriteByte(piece[i])
		}
		start = i + 1
	}
	return b.String()
}

// A path segment that reads as a key is masked whole: 32 or more hex characters; 32 or more base64url characters with a
// digit, a capital and a small letter (a product's slug, in small letters, stays); a JSON web token; or, after a segment
// that names a one-time link (/reset/, /magic/, /verify/…), 16 or more base64url characters with a digit. A UUID is an
// id, never masked. The extension's mask.js reads a path the same way.
var (
	pathHex      = regexp.MustCompile(`^[A-Fa-f0-9]{32,}$`)
	pathBase64   = regexp.MustCompile(`^[A-Za-z0-9_-]{32,}={0,2}$`)
	pathShortKey = regexp.MustCompile(`^[A-Za-z0-9_-]{16,}$`)
	pathJWT      = regexp.MustCompile(`^eyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]*$`)
	pathUUID     = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	pathOneTime  = regexp.MustCompile(`(?i)(?:reset|magic|verify|verification|confirm|activate|activation|invite|token|login|signin|password|unsubscribe|auth|sso|callback|share|download)`)
	pathJoined   = regexp.MustCompile(`(?i)^(?:reset|magic|verify|verification|confirm|activate|activation|invite|token|login|signin|password|unsubscribe|auth|sso|callback|share|download|email|account|forgot|new|set|change|user|link)+$`)
	pathWord     = regexp.MustCompile(`^(?:[A-Z]?[a-z]*|[0-9]+|[A-Z]+|[0-9]+[A-Za-z]{1,3}|[A-Z]{1,4}[0-9]{1,4})$`)
	pathCamel    = regexp.MustCompile(`([a-z])([A-Z])`)
	pathExt      = regexp.MustCompile(`^(.+?)(?:\.[A-Za-z0-9]{1,5}){1,2}$`)
	pathDigit    = regexp.MustCompile(`[0-9]`)
	pathUpper    = regexp.MustCompile(`[A-Z]`)
	pathLower    = regexp.MustCompile(`[a-z]`)
)

// maskPath is a raw path with each segment that reads as a key masked whole, and each credential matrix parameter's
// value masked (/p;jsessionid=…), as a query's is.
func maskPath(raw string) string {
	segs := strings.Split(raw, "/")
	prev := ""
	for i, seg := range segs {
		name, params, matrix := strings.Cut(seg, ";")
		plain, err := url.PathUnescape(name)
		switch {
		case err != nil || !utf8.ValidString(plain):
			name = url.PathEscape(maskedValue)
		case pathKey(plain, prev):
			name = url.PathEscape(maskedValue)
		}
		if matrix {
			name += ";" + maskQuery(params, nil)
		}
		segs[i] = name
		prev = plain
	}
	return strings.Join(segs, "/")
}

func pathKey(seg, prev string) bool {
	if pathJWT.MatchString(seg) {
		return true
	}
	// A key with a file's extension (<key>.pdf) is still a key.
	if m := pathExt.FindStringSubmatch(seg); m != nil {
		seg = m[1]
	}
	oneTime := false
	// The segment before, split into its words: on -, _ and ., and where a small letter meets a capital (ResetPassword).
	for _, part := range strings.FieldsFunc(pathCamel.ReplaceAllString(prev, "$1-$2"), func(r rune) bool { return r == '-' || r == '_' || r == '.' }) {
		// A word part made only of these words run together (resetpassword, magiclink, verifyemail), one of them
		// a one-time word.
		oneTime = oneTime || (pathJoined.MatchString(part) && pathOneTime.MatchString(part))
	}
	switch {
	case pathHex.MatchString(seg):
		return true
	// A UUID is an id, but after a one-time word (/reset/<uuid>) it's the link's key.
	case pathUUID.MatchString(seg):
		return oneTime
	case !pathDigit.MatchString(seg):
		return false
	// Long base64url with both cases, unless it's a slug: every part between - and _ shaped as a word (Blue, 12, QLED,
	// 4K, PS5). A random key's parts mix cases and digits.
	case pathBase64.MatchString(seg) && pathUpper.MatchString(seg) && pathLower.MatchString(seg) && !slug(seg):
		return true
	}
	return oneTime && pathShortKey.MatchString(seg)
}

// dotSegments is a raw path with its dot segments resolved as a browser resolves them (WHATWG URL): on the path as
// written, so %2F is never a separator, and with %2e read as a dot; an empty path is "/".
func dotSegments(raw string) string {
	if raw == "" {
		return "/"
	}
	segs := strings.Split(strings.TrimPrefix(raw, "/"), "/")
	out := make([]string, 0, len(segs))
	for i, seg := range segs {
		last := i == len(segs)-1
		switch strings.ToLower(seg) {
		case "..", ".%2e", "%2e.", "%2e%2e":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		case ".", "%2e":
			if last {
				out = append(out, "")
			}
		default:
			out = append(out, seg)
		}
	}
	return "/" + strings.Join(out, "/")
}

// slug says every part of a segment, between - and _, is shaped as a word.
// A plain fragment's piece that reads as a key: a path segment's key with no segment before it, or 16 or more base64url
// characters with both cases that are neither a slug nor a run of whole words (#ProductDetails). The extension's
// fragmentKey matches.
var fragmentWords = regexp.MustCompile(`^[a-z]*(?:[A-Z][a-z]{2,})+$`)

// A whole fragment that is one key in base64 or base64url, padded or not (#<key>==, #ab+c/d…), read before it could pass
// as a route or as parameters; with a /, unless every part of it is a word. The extension's fragmentWholeKey matches.
var fragmentWholeKeyShape = regexp.MustCompile(`^[A-Za-z0-9+/_-]{16,}={0,2}$`)

func fragmentWholeKey(route string) bool {
	if strings.HasPrefix(route, "!") {
		return false
	}
	plain, err := url.PathUnescape(route)
	if err != nil {
		return false
	}
	// = padding or a + is base64's own mark: a route never has one. Without either, it needs a digit or a /, and a
	// leading / is a route's (#/reset/<key>).
	marked := strings.HasSuffix(plain, "=") || strings.Contains(plain, "+")
	if !marked && (strings.HasPrefix(plain, "/") || !strings.ContainsAny(plain, "0123456789/")) {
		return false
	}
	if !fragmentWholeKeyShape.MatchString(plain) || !strings.ContainsAny(plain, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") ||
		!strings.ContainsAny(plain, "abcdefghijklmnopqrstuvwxyz") {
		return false
	}
	if marked || !strings.Contains(plain, "/") {
		return true
	}
	// With a /, it's a route, not a key, only when every part of it is a word (#docs/getting-started).
	for _, part := range strings.Split(strings.TrimRight(plain, "="), "/") {
		if part != "" && !slug(part) {
			return true
		}
	}
	return false
}

func fragmentKey(piece string) bool {
	if piece == "" {
		return false
	}
	plain, err := url.PathUnescape(piece)
	if err != nil || !utf8.ValidString(plain) {
		return true
	}
	if pathKey(plain, "") {
		return true
	}
	return pathShortKey.MatchString(plain) && strings.ContainsAny(plain, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") &&
		strings.ContainsAny(plain, "abcdefghijklmnopqrstuvwxyz") && !slug(plain) && !fragmentWords.MatchString(plain)
}

func slug(seg string) bool {
	for _, part := range strings.FieldsFunc(seg, func(r rune) bool { return r == '-' || r == '_' }) {
		if !pathWord.MatchString(part) {
			return false
		}
	}
	return true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// nameCamel, nameAcronym, nameDigits and nameSplit read a parameter's name
// as words: where a small letter or a digit meets a capital (accessKey), where
// an acronym meets a word (SSHKey), where a letter meets a digit (key2), and
// on anything but a letter or a digit.
var (
	nameCamel   = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	nameAcronym = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
	nameDigits  = regexp.MustCompile(`([A-Za-z])([0-9])`)
	nameSplit   = regexp.MustCompile(`[^A-Za-z0-9]+`)
)

// credentialName says a parameter's name is a credential's: the whole name,
// or any one of its words (client.key, data[key], accessKey, resetCode), is
// one of the exact names, or a credential word is anywhere in it. The
// extension's mask.js reads a name the same way.
func credentialName(name string) bool {
	if credentialParams.MatchString(name) || credentialInName.MatchString(name) {
		return true
	}
	spaced := nameDigits.ReplaceAllString(nameAcronym.ReplaceAllString(nameCamel.ReplaceAllString(name, "$1 $2"), "$1 $2"), "$1 $2")
	for _, word := range nameSplit.Split(spaced, -1) {
		if word != "" && credentialParams.MatchString(word) {
			return true
		}
	}
	return false
}

// holdsCredential says a parameter's value, as written or percent-decoded up to three times, holds a credential
// parameter: a piece at its start or after ? # & or ; whose name, before its =, is a credential's
// (next=%2Freset%3Ftoken%3D…, a return address carrying a code). The extension's holdsCredential matches: a value that
// doesn't decode, or isn't UTF-8 once decoded, is read no further.
func holdsCredential(value string) bool {
	d := value
	for range 4 {
		for _, piece := range strings.FieldsFunc(d, func(r rune) bool { return strings.ContainsRune("?#&;", r) }) {
			if eq := strings.IndexByte(piece, '='); eq > 0 && credentialName(piece[:eq]) {
				return true
			}
		}
		next, err := url.PathUnescape(d)
		if err != nil || !utf8.ValidString(next) || next == d {
			return false
		}
		d = next
	}
	return false
}

// maskQuery is a raw query with each credential parameter's value masked,
// every pair split on & and on ; (which some servers read as &), and every
// other pair kept as written, as each is that the taf itself sent (own). A name that doesn't decode, or isn't UTF-8
// once decoded, is masked too.
func maskQuery(raw string, own map[string]bool) string {
	var b strings.Builder
	for raw != "" {
		end := strings.IndexAny(raw, "&;")
		pair, sep := raw, ""
		if end >= 0 {
			pair, sep, raw = raw[:end], raw[end:end+1], raw[end+1:]
		} else {
			raw = ""
		}
		name, _, valued := strings.Cut(pair, "=")
		switch {
		case own[pair]:
		case fragmentWholeKey(pair):
			// A pair that is one key, padded or not, with no value of its own (?<key>==&lang=en, #<key>&x=1), is masked whole.
			pair = url.PathEscape(maskedValue)
		case !valued && fragmentKey(pair):
			pair = url.PathEscape(maskedValue)
		case valued:
			plain, err := url.QueryUnescape(name)
			if err != nil || !utf8.ValidString(plain) || credentialName(plain) || holdsCredential(pair[len(name)+1:]) {
				pair = name + "=" + url.QueryEscape(maskedValue)
			}
		}
		b.WriteString(pair)
		b.WriteString(sep)
	}
	return b.String()
}

// refusedWords are the words that make a target no view act's, in the
// languages of the shared vector: the extension's list, word for word
// (testdata/browser-read.json; a test keeps them the same). They only ever
// refuse: no word makes a click a view, what it does while it runs does
// (a send fails it, and so does a page off its host and path).
var (
	refusedWords = map[string][]string{
		"en": {"buy", "add to cart", "add to basket", "checkout", "pay", "order", "subscribe", "sign up", "sign in", "log in", "log out", "delete", "remove", "confirm", "accept"},
		"de": {"kaufen", "in den warenkorb", "zur kasse", "bezahlen", "bestellen", "abonnieren", "registrieren", "anmelden", "abmelden", "löschen", "entfernen", "bestätigen", "akzeptieren"},
		"fr": {"acheter", "ajouter au panier", "commander", "payer", "s'abonner", "s'inscrire", "se connecter", "se déconnecter", "supprimer", "confirmer", "accepter"},
		"es": {"comprar", "añadir al carrito", "pagar", "pedido", "suscribirse", "registrarse", "iniciar sesión", "cerrar sesión", "eliminar", "confirmar", "aceptar"},
		"ja": {"カートに入れる", "購入", "購入する", "注文", "レジに進む", "支払", "ログイン", "ログアウト", "登録", "削除", "同意"},
	}
	// submitWords are the words that send or book, beside the refused ones:
	// a control named by one submits (SubmitsByName). The extension's list,
	// word for word (testdata/browser-acts.json `submit_words`; a test keeps
	// them the same). A limit, as the vector says: only these five
	// languages, so a control named only in another reads as not
	// submitting; the fence still holds whatever it sends.
	submitWords = map[string][]string{
		"en": {"send", "submit", "book", "book now", "reserve", "apply", "post", "publish", "share", "save"},
		"de": {"senden", "absenden", "abschicken", "buchen", "reservieren", "bewerben", "veröffentlichen", "teilen", "speichern"},
		"fr": {"envoyer", "soumettre", "réserver", "postuler", "publier", "partager", "enregistrer"},
		"es": {"enviar", "reservar", "solicitar", "publicar", "compartir", "guardar"},
		"ja": {"送信", "予約", "応募", "投稿", "公開", "共有", "保存"},
	}
	refusedTest = wordTest(refusedWords)
	submitTest  = wordTest(submitWords)
)

// wordTest is one test for a word list, as the extension's: a whole word
// in scripts written with spaces (a Latin word: letters, spaces,
// apostrophes and hyphens), anywhere in text for the others.
func wordTest(lists map[string][]string) func(string) bool {
	var spaced, unspaced []string
	for _, l := range []string{"en", "de", "fr", "es", "ja"} {
		for _, w := range lists[l] {
			if spacedWord.MatchString(w) && latin.MatchString(w) {
				spaced = append(spaced, regexp.QuoteMeta(w))
			} else {
				unspaced = append(unspaced, w)
			}
		}
	}
	re := regexp.MustCompile(`(^|[^\pL])(` + strings.Join(spaced, "|") + `)($|[^\pL])`)
	return func(t string) bool {
		if re.MatchString(t) {
			return true
		}
		for _, w := range unspaced {
			if strings.Contains(t, w) {
				return true
			}
		}
		return false
	}
}

var (
	spacedWord = regexp.MustCompile(`^[\pL\s'’-]+$`)
	latin      = regexp.MustCompile(`\p{Latin}`)
)

// RefusedIn says text holds a refused word, in any of the lists' languages.
func RefusedIn(text string) bool {
	return refusedTest(strings.ReplaceAll(strings.ToLower(text), "’", "'"))
}

// SubmitsByName says a control named text submits by its own words: a
// refused word, or one that sends or books (submitWords).
func SubmitsByName(text string) bool {
	return RefusedIn(text) || submitTest(strings.ReplaceAll(strings.ToLower(text), "’", "'"))
}

// CheckView is planque's guard on a view step, before it goes out: the
// target ref is in latest (the latest structured read; else page_changed),
// carries the step's kind as its act (else not_a_view), a link's address
// is https on one of sites (else off_site), and neither its name nor the
// text of the item around it (its list item, tile or article) holds a
// refused word (else refused_word). An option chosen must be one of the
// target's own. The reader checks again on the page itself.
func CheckView(latest []Node, ref, kind, choose string, sites []string) (code, why string) {
	path := findRef(latest, ref)
	if path == nil {
		return CodePageChanged, "the ref isn't in the latest read: read the page again"
	}
	n := path[len(path)-1]
	if n.Act == "" || n.Act != kind {
		return CodeNotAView, "that control isn't one a view act may use as " + kind
	}
	if kind == ViewLink || (kind == ViewPage && n.URL != "") {
		if c, _ := Allowed(n.URL, sites); c != "" || len(sites) == 0 {
			return CodeOffSite, "the link goes off the grant's sites"
		}
	}
	if RefusedIn(n.Name) {
		return CodeRefusedWrd, "the control's words are a send, a sign-in or a purchase"
	}
	for i := len(path) - 2; i >= 0; i-- {
		if itemRoles[path[i].Role] {
			if RefusedIn(textOf(path[i])) {
				return CodeRefusedWrd, "the item around the control has a send, sign-in or purchase word"
			}
			break
		}
	}
	if kind == ViewSelect {
		if choose == "" {
			return CodeNotAView, "a sort or filter view act names the option to choose"
		}
		found := false
		for _, c := range n.Children {
			if c.Role == "option" && c.Name == choose {
				found = true
			}
		}
		if !found {
			return CodeNotAView, "the option isn't one of that control's"
		}
		if RefusedIn(choose) {
			return CodeRefusedWrd, "the option's words are a send, a sign-in or a purchase"
		}
	} else if choose != "" {
		return CodeNotAView, "only a sort or filter view act names an option"
	}
	return "", ""
}

// itemRoles are the roles of an item a target sits in, for its nearby text.
var itemRoles = map[string]bool{"listitem": true, "article": true}

// findRef is the path from the tree's top to the node ref, or nil.
func findRef(nodes []Node, ref string) []Node {
	for _, n := range nodes {
		if n.Ref == ref {
			return []Node{n}
		}
		if p := findRef(n.Children, ref); p != nil {
			return append([]Node{n}, p...)
		}
	}
	return nil
}

// textOf is n's name and its descendants', in document order.
func textOf(n Node) string {
	var b strings.Builder
	var walk func(Node)
	walk = func(n Node) {
		if n.Name != "" {
			b.WriteString(n.Name)
			b.WriteByte(' ')
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// TreeRequest is a structured read asked of the hosted worker: read_page's
// subtree or next part and most elements, or find's query.
type TreeRequest struct {
	Ref         string `json:"ref,omitempty"`
	From        string `json:"from,omitempty"`
	FromPrint   string `json:"from_print,omitempty"`
	MaxElements int    `json:"max_elements,omitempty"`
	Query       string `json:"query,omitempty"`
}

// ViewRequest is a view act asked of the hosted worker: a node of the
// latest read (ReadID), its kind, and a sort or filter's option.
type ViewRequest struct {
	ReadID string `json:"read_id"`
	Ref    string `json:"ref"`
	Kind   string `json:"kind"`
	Choose string `json:"choose,omitempty"`
}

// NodeAt is the node ref names in a tree, or nil.
func NodeAt(tree []Node, ref string) *Node {
	p := findRef(tree, ref)
	if p == nil {
		return nil
	}
	n := p[len(p)-1]
	return &n
}

// PathTo is the path from the tree's top to the node ref names, the node
// last, or nil.
func PathTo(tree []Node, ref string) []Node { return findRef(tree, ref) }

// ItemRole says role is an item's (a list item, a tile, an article): the
// one a node sits in, whose text is the node's nearby text.
func ItemRole(role string) bool { return itemRoles[role] }
