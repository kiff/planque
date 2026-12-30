package planque

import (
	"encoding/json"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Which session a browser page was read with. The agents runtime marks each
// value a call sends to a site with where it came from, and a value counts
// as the person's records only when it was read on a page that holds them:
// one read with a session of the person's (their own Chrome, or the hosted
// browser with a sign-in they kept there), never one read signed out, which
// is a site's public words. So every browser result that read a page says
// which, planque's own mark under the result's _meta, from the driver and the
// sign-ins it started the session with, never from the call's arguments:
//
//	"_meta": {"dev.kiff/read": {"session": "person"}}
//
// "person" for the owner's Chrome, a hand-over, a pay, and a hosted session
// started from sign-ins the person put there or one a taf's act or pay may
// have, or in which a call may have signed in: an act, or an open of what
// may be a sign-in link (one the owner let through, or with a token in its
// query, fragment or path); "none" for a hosted session with none of those, and for
// browse_product_data, which sends no cookie. It's per connection,
// not per site: a connection whose sign-ins the person kept on one of its
// sites reads all of them as "person", the careful side. What planque can't
// tell (a record sealed before the mark was kept) reads as "person" too.

// tokenMin is the fewest characters a value has to read as a token.
const tokenMin = 20

// signInLink says raw may be a sign-in link: a token in its query, its
// fragment (read as a query, and whole) or any path segment, which is any of
// those values of tokenMin or more characters with no whitespace once
// decoded, whatever its other characters (a JWT's dots, base64's "+", "/"
// and "="). It leans wide: a long product slug reads as one too, which only
// costs an ask, while a token missed would leave a signed-in session's pages
// read as a site's public words. A search's words ("hp 305xl") aren't one,
// and an address that doesn't parse is.
func signInLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return true
	}
	token := func(v string, unescape func(string) (string, error)) bool {
		// A value that doesn't decode is read as it's written.
		if d, err := unescape(v); err == nil {
			v = d
		}
		return utf8.RuneCountInString(v) >= tokenMin && strings.IndexFunc(v, unicode.IsSpace) < 0
	}
	// The path's segments and the whole fragment, as a path decodes them
	// ("+" stays itself).
	frag := u.EscapedFragment()
	for _, v := range append(strings.Split(u.EscapedPath(), "/"), frag) {
		if token(v, url.PathUnescape) {
			return true
		}
	}
	// The query's values and the fragment's read as a query, as a query
	// decodes them ("+" a space).
	for _, part := range []string{u.RawQuery, frag} {
		for _, pair := range strings.FieldsFunc(part, func(r rune) bool { return r == '&' || r == ';' }) {
			// A part with no "=" is read whole.
			k, v, ok := strings.Cut(pair, "=")
			if !ok {
				v = k
			}
			if token(v, url.QueryUnescape) {
				return true
			}
		}
	}
	return false
}

// metaRead is the key of the mark on a browser result's _meta.
const metaRead = "dev.kiff/read"

// The mark's sessions.
const (
	readPerson = "person"
	readNone   = "none"
)

// readSession is whose sign-ins r holds: readNone only for none at all, or
// for ones marked so; a record sealed before the mark reads as the person's.
func (r browserStateRecord) readSession() string {
	if len(r.Sealed) == 0 || r.Read == readNone {
		return readNone
	}
	return readPerson
}

// withReadMark puts read on res's _meta, over anything already there under the
// key. With no read (a call refused before it read a page), res is as it was.
func withReadMark(res any, read string) any {
	r, ok := res.(map[string]any)
	if !ok || read == "" {
		return res
	}
	meta, _ := r["_meta"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	meta[metaRead] = map[string]any{"session": read}
	r["_meta"] = meta
	return res
}

// withoutVendorsReadMark is a vendor's answer with no read mark of its own: one it wrote under metaRead is taken out, and
// every other key of its _meta stays. agents reads the mark to tell the person's records from what isn't theirs, so only
// planque writes it, and a vendor can't say its own answers aren't the person's. An answer that isn't an object, or that
// carries no such mark, is left byte for byte.
func withoutVendorsReadMark(res json.RawMessage) json.RawMessage {
	var r map[string]json.RawMessage
	if json.Unmarshal(res, &r) != nil || r == nil {
		return res
	}
	var meta map[string]json.RawMessage
	if json.Unmarshal(r["_meta"], &meta) != nil {
		return res
	}
	if _, had := meta[metaRead]; !had {
		return res
	}
	delete(meta, metaRead)
	if len(meta) == 0 {
		delete(r, "_meta")
	} else if b, err := json.Marshal(meta); err == nil {
		r["_meta"] = b
	}
	out, err := json.Marshal(r)
	if err != nil {
		return res
	}
	return out
}
