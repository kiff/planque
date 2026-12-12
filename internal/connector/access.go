package connector

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/kiff/planque/deploy/guides"
)

// A read that hands out access is not a read. A temporary download link, a
// signed URL, a share or setup link, or an access token lets whoever holds it
// in, with no sign-in, until it expires: what the call returns changes who can
// open what. The provider's read-only mark says the call changes nothing in
// the account, and that's true, so the mark proves nothing here. Such a tool
// is unproved everywhere planque says what a tool does (Reads): it's held on
// an account without KIFF's mark, and KIFF is told it writes, so KIFF asks.
//
// What decides is what the call returns, by its shape (AccessByResponse), or a
// reviewed guide that marks the tool a write (reviewedWrite): never a word in
// its description. A name never lowers a class: it can only raise one, when it
// ends in what such a read returns (accessByName), as a backstop.

// credentialProps are response properties that hand out a credential. A page,
// sync or cursor token is the provider's own bookmark, and isn't one; a bare
// token is one only beside how long it lasts.
var credentialProps = map[string]bool{
	"accesstoken": true, "refreshtoken": true, "idtoken": true, "sessiontoken": true, "bearertoken": true,
	"apikey": true, "apitoken": true, "clientsecret": true, "secret": true, "privatekey": true, "password": true,
}

// expiryProps are the ends of response properties that say how long
// something lasts (isExpiry).
var expiryProps = map[string]bool{
	"expires": true, "expiresat": true, "expiresin": true, "expiration": true, "expirationtime": true,
	"expirationdate": true, "expiry": true, "expiresafter": true, "validuntil": true, "ttl": true,
}

// scopeProps are response properties that say what something opens.
var scopeProps = map[string]bool{"scope": true, "scopes": true}

// linkProps are response properties that hold a link.
var linkProps = map[string]bool{"url": true, "uri": true, "link": true, "href": true}

// accessName is a name that ends in a link that lets its holder in, or in a
// credential, once the toolkit's prefix is dropped.
var accessName = regexp.MustCompile(`(^|_)((temp|temporary|signed|presigned|expiring|share|shared|sharing|setup|invite|magic)(_download)?_(link|links|url|urls|uri)|(access|refresh|session|bearer)_tokens?)$|(^|_)presigned(_|$)`)

// readThrough is the part of a name that says what the read goes by, not
// what it returns: GET_DRIVE_ITEM_BY_SHARING_URL reads the item a link names.
var readThrough = regexp.MustCompile(`_(by|from|via|with)_[a-z0-9_]*(link|links|url|urls|uri|token|tokens)$`)

// HandsOutAccess reports whether a call of the tool hands out access: by
// what it returns (AccessByResponse), or by its name (accessByName), which
// only raises. It only ever makes a tool a write.
func HandsOutAccess(toolkit, slug string, output json.RawMessage) bool {
	return AccessByResponse(output) || accessByName(toolkit, slug)
}

// accessByName is a name that ends in a link that lets its holder in, or in a
// credential, once the toolkit's prefix is dropped, and doesn't read through
// one it's given.
func accessByName(toolkit, slug string) bool {
	name := strings.ToLower(strings.TrimPrefix(strings.ToLower(slug), strings.ToLower(toolkit)+"_"))
	name = strings.NewReplacer("-", "_", " ", "_", ".", "_").Replace(name)
	// What it goes by (BY_SHARING_URL, FROM_REFRESH_TOKEN) or is for
	// (FOR_UPLOAD) comes off first: what's left is what it returns.
	for _, tail := range []*regexp.Regexp{readThrough, forWhat} {
		if i := tail.FindStringIndex(name); i != nil {
			name = name[:i[0]]
		}
	}
	return accessName.MatchString(name)
}

// forWhat is what a name says its result is for: GET_SIGNED_URL_FOR_UPLOAD.
var forWhat = regexp.MustCompile(`_(for|to)_[a-z0-9_]+$`)

// reviewedWrite: the app's reviewed guide marks the tool a write. A person
// checked it against the vendor's reference (Dropbox's temporary link is a
// read by the provider's mark, and its answer is only a link and the file's
// details, with the four hours in the words alone).
func reviewedWrite(toolkit, slug string) bool {
	return slices.ContainsFunc(guides.Writes(strings.ToLower(toolkit)), func(w string) bool { return strings.EqualFold(w, slug) })
}

// maxAccessVisits bounds the nodes one response schema's walk visits.
const maxAccessVisits = 500

// AccessByResponse reports whether a call's response schema hands out access,
// by its shape alone, at any depth (properties, an array's items, anyOf,
// oneOf, allOf, and references within the schema), up to maxAccessVisits
// nodes:
//   - a property the schema marks as a credential (format password, or
//     writeOnly), or one that is one (an access, refresh, id or session token,
//     an API key, a client secret, a private key);
//   - or, in one object, a string that is a link (format uri, or a url, uri,
//     link or href) or a token, beside a field that says how long it lasts or
//     what it opens (an expiry or a scope): {url, expiresAt}, {token, scope}.
//
// A link with nothing beside it (an issue's html_url) and the provider's own
// bookmark (a page or sync token) are no access.
func AccessByResponse(output json.RawMessage) bool {
	if len(output) == 0 {
		return false
	}
	var root map[string]any
	if json.Unmarshal(output, &root) != nil {
		return false
	}
	defs := map[string]map[string]any{}
	for _, key := range []string{"$defs", "definitions"} {
		if m, ok := root[key].(map[string]any); ok {
			for name, d := range m {
				if dm, ok := d.(map[string]any); ok {
					defs["#/"+key+"/"+name] = dm
				}
			}
		}
	}
	// deref is the definition a property's $ref names, following a chain of
	// references a few hops at most: nil for none, or one it can't find.
	deref := func(p map[string]any) map[string]any {
		var d map[string]any
		for hop := 0; hop < 8 && p != nil; hop++ {
			ref, ok := p["$ref"].(string)
			if !ok {
				return d
			}
			p = defs[ref]
			d = p
		}
		return d
	}
	// A schema too big to walk whole is held as access: what wasn't read
	// can't be said to let no one in.
	visits, exhausted, seen := 0, false, map[string]bool{}
	var walk func(n map[string]any) bool
	walk = func(n map[string]any) bool {
		if n == nil {
			return false
		}
		if visits >= maxAccessVisits {
			exhausted = true
			return false
		}
		visits++
		if ref, ok := n["$ref"].(string); ok {
			// Each definition is walked once: met again (a cycle, or a
			// second use), it has nothing new to say.
			if seen[ref] {
				return false
			}
			seen[ref] = true
			return walk(defs[ref])
		}
		props, _ := n["properties"].(map[string]any)
		link, token, lasts := false, false, false
		// In the properties' sorted order, so a schema reads the same each time.
		names := make([]string, 0, len(props))
		for prop := range props {
			names = append(names, prop)
		}
		slices.Sort(names)
		for _, prop := range names {
			pm, _ := props[prop].(map[string]any)
			// A property defined by reference is read as its definition too:
			// its format and marks are there ({"$ref": "#/$defs/Url"}).
			rd := deref(pm)
			k := strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.ToLower(prop))
			if credentialProps[k] || markedCredential(pm) || markedCredential(rd) {
				return true
			}
			if stringTyped(pm) {
				link = link || isLink(k, pm) || isLink(k, rd)
				token = token || strings.HasSuffix(k, "token") && !bookmark(k)
			}
			lasts = lasts || isExpiry(k) || scopeProps[k]
			if walk(pm) {
				return true
			}
		}
		// A link or a token beside how long it lasts, or what it opens, lets
		// its holder in until then.
		if (link || token) && lasts {
			return true
		}
		if items, ok := n["items"].(map[string]any); ok && walk(items) {
			return true
		}
		for _, key := range []string{"anyOf", "oneOf", "allOf"} {
			alts, _ := n[key].([]any)
			for _, a := range alts {
				if am, ok := a.(map[string]any); ok && walk(am) {
					return true
				}
			}
		}
		return false
	}
	return walk(root) || exhausted
}

// isExpiry: a property that says how long something lasts, by its name's
// end, so a prefix keeps it one: download_expires_at, url_expiry,
// link_expires_in.
func isExpiry(k string) bool {
	for e := range expiryProps {
		if strings.HasSuffix(k, e) {
			return true
		}
	}
	return false
}

// markedCredential: the schema says the value is a secret (format password,
// writeOnly).
func markedCredential(p map[string]any) bool {
	if p == nil {
		return false
	}
	f, _ := p["format"].(string)
	w, _ := p["writeOnly"].(bool)
	return strings.EqualFold(f, "password") || w
}

// stringTyped: the property is a string, or untyped (a schema that leaves the
// type out could hold one).
func stringTyped(p map[string]any) bool {
	if p == nil {
		return false
	}
	switch t := p["type"].(type) {
	case nil:
		return true
	case string:
		return t == "string"
	case []any:
		return slices.Contains(t, any("string"))
	}
	return false
}

// isLink: a link by its format, or a url, uri, link or href.
func isLink(k string, p map[string]any) bool {
	switch f, _ := p["format"].(string); strings.ToLower(f) {
	case "uri", "url", "iri", "uri-reference":
		return true
	}
	for l := range linkProps {
		if strings.HasSuffix(k, l) {
			return true
		}
	}
	return false
}

// bookmark is a provider's own place in a list, not a credential.
func bookmark(k string) bool {
	for _, b := range []string{"page", "next", "sync", "cursor", "continuation", "resume", "delta", "pagination", "csrf"} {
		if strings.HasPrefix(k, b) {
			return true
		}
	}
	return false
}
