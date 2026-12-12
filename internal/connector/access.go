package connector

import (
	"encoding/json"
	"regexp"
	"strings"
)

// A read that hands out access is not a read. A temporary download link, a
// signed or presigned URL, a share or setup link, or an access token lets
// whoever holds it in, with no sign-in, until it expires: what the call
// returns changes who can open what. The provider's read-only mark says the
// call changes nothing in the account, and that's true, so the mark proves
// nothing here. Such a tool is unproved everywhere planque says what a tool
// does (Reads): it's held on an account without KIFF's mark, and KIFF is told
// it writes, so KIFF asks.
//
// What the call returns decides, read from its response schema when the
// provider sends one, and from its description. A name never lowers a class:
// it can only raise one, when it ends in what such a read returns
// (GET_TEMPORARY_LINK, GET_FILE_SIGNED_URL, FETCH_PROVIDER_ACCESS_TOKEN).
// A read that takes a link and reads through it (GET_SHARED_LINK_FILE,
// GET_DRIVE_ITEM_BY_SHARING_URL) makes no link, and stays a read.

// accessLinkWords are the words before a link, URL or URI that say it lets
// its holder in: TempDownloadUri, signed_url, presignedUrl, share_link.
var accessLinkWords = []string{"temp", "temporary", "signed", "presigned", "expiring", "share", "shared", "sharing", "setup", "invite", "magic"}

// credentialProps are response properties that hand out a credential. A page,
// sync or cursor token is the provider's own bookmark, and isn't one; a bare
// token is one only beside how long it lasts.
var credentialProps = map[string]bool{
	"accesstoken": true, "refreshtoken": true, "idtoken": true, "sessiontoken": true, "bearertoken": true,
	"apikey": true, "apitoken": true, "clientsecret": true, "secret": true, "privatekey": true, "password": true,
}

// expiryProps are response properties that say how long something lasts.
var expiryProps = map[string]bool{
	"expires": true, "expiresat": true, "expiresin": true, "expiration": true, "expirationtime": true,
	"expirationdate": true, "expiry": true, "expiresafter": true, "validuntil": true, "ttl": true,
}

// linkProps are response properties that hold a link.
var linkProps = map[string]bool{"url": true, "uri": true, "link": true, "href": true}

// accessWords is a description that says the call hands out a link that lets
// its holder in, or a credential.
var accessWords = regexp.MustCompile(`(?i)\b(temporary|temporarily|time[- ]limited|short[- ]lived|expiring|(pre-?)?signed|shareable|sharing)\b[^.]{0,40}\b(link|url|uri)s?\b|\b(link|url)s?\b[^.]{0,40}\b(expires?|stops? working|valid for|is valid until)\b|\breturns?\b[^.]{0,40}\b(access|refresh|bearer|session) tokens?\b`)

// accessName is a name that ends in a link that lets its holder in, or in a
// credential, once the toolkit's prefix is dropped.
var accessName = regexp.MustCompile(`(^|_)((temp|temporary|signed|presigned|expiring|share|shared|sharing|setup|invite|magic)(_download)?_(link|links|url|urls|uri)|(access|refresh|session|bearer)_tokens?)$|(^|_)presigned(_|$)`)

// readThrough is a name whose link is what the read goes by, not what it
// returns: GET_DRIVE_ITEM_BY_SHARING_URL reads the item a link names.
var readThrough = regexp.MustCompile(`_(by|from|via|with)_[a-z_]*(link|links|url|urls|uri|token|tokens)$`)

// HandsOutAccess reports whether a call of the tool hands out access: its
// response schema has a property that is such a link or a credential, or a
// link beside how long it lasts; its description says so; or its name ends in
// one. It only ever makes a tool a write.
func HandsOutAccess(toolkit, slug, description string, output json.RawMessage) bool {
	name := strings.ToLower(strings.TrimPrefix(strings.ToLower(slug), strings.ToLower(toolkit)+"_"))
	name = strings.NewReplacer("-", "_", " ", "_", ".", "_").Replace(name)
	if (accessName.MatchString(name) && !readThrough.MatchString(name)) || accessWords.MatchString(description) {
		return true
	}
	return outputHandsOutAccess(output)
}

// maxAccessVisits bounds the nodes one response schema's walk visits.
const maxAccessVisits = 500

// outputHandsOutAccess walks a response schema's properties, an array's items
// and alternatives, at any depth, following references within the schema,
// up to maxAccessVisits nodes.
func outputHandsOutAccess(output json.RawMessage) bool {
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
	visits := 0
	var walk func(n map[string]any) bool
	walk = func(n map[string]any) bool {
		if n == nil || visits >= maxAccessVisits {
			return false
		}
		visits++
		if ref, ok := n["$ref"].(string); ok {
			return walk(defs[ref])
		}
		props, _ := n["properties"].(map[string]any)
		link, token, expiry := false, false, false
		for prop, p := range props {
			k := strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.ToLower(prop))
			if credentialProps[k] {
				return true
			}
			for _, w := range accessLinkWords {
				for l := range linkProps {
					if strings.HasPrefix(k, w) && strings.HasSuffix(k, l) {
						return true
					}
				}
			}
			link = link || linkProps[k] || strings.HasSuffix(k, "url") || strings.HasSuffix(k, "uri") || strings.HasSuffix(k, "link")
			token = token || k == "token"
			expiry = expiry || expiryProps[k]
			if pm, ok := p.(map[string]any); ok && walk(pm) {
				return true
			}
		}
		// A link or a bare token beside how long it lasts is one that lets
		// its holder in until then: {url, expires_at}, {token, expires_at}.
		if (link || token) && expiry {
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
	return walk(root)
}
