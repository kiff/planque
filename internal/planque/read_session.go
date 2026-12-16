package planque

import (
	"net/url"
	"strings"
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
// query); "none" for a hosted session with none of those, and for
// browse_product_data, which sends no cookie. It's per connection,
// not per site: a connection whose sign-ins the person kept on one of its
// sites reads all of them as "person", the careful side. What planque can't
// tell (a record sealed before the mark was kept) reads as "person" too.

// tokenMin is the fewest characters a query value has to read as a token.
const tokenMin = 20

// signInLink says raw's query carries a value shaped like a sign-in token:
// after decoding, tokenMin or more characters, each a letter, a digit, "-"
// or "_", under any parameter. A search's words ("hp 305xl"), or a value
// with any other character, isn't one.
func signInLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	q, _ := url.ParseQuery(u.RawQuery)
	for _, vs := range q {
		for _, v := range vs {
			if len(v) >= tokenMin && strings.Trim(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") == "" {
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
