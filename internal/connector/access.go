package connector

import (
	"bytes"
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
// reviewed guide that marks the tool a write, or a reviewed entry its guide
// can't hold yet (reviewedWrite): never a word in
// its description. A name never lowers a class: it can only raise one, when it
// ends in what such a read returns (accessByName), as a backstop.

// credentialProps are response properties that hand out a credential. A page,
// sync or cursor token is the provider's own bookmark, and isn't one; a bare
// token is one only beside how long it lasts.
var credentialProps = map[string]bool{
	"accesstoken": true, "refreshtoken": true, "idtoken": true, "sessiontoken": true, "bearertoken": true,
	"apikey": true, "apitoken": true, "clientsecret": true, "secret": true, "privatekey": true, "password": true,
}

// credentialLink says a response property, k as credentialProps reads it,
// is a link that carries its own credential: Zoom's start_url (the host's
// start link, signed with the host's zak token), or any link whose name also
// names a token, a zak, a secret or a password. Whoever holds such a link
// acts as its owner with no sign-in, so the link is the credential.
func credentialLink(k string) bool {
	if k == "starturl" {
		return true
	}
	if !strings.HasSuffix(k, "url") && !strings.HasSuffix(k, "uri") && !strings.HasSuffix(k, "link") {
		return false
	}
	for _, w := range []string{"token", "zak", "secret", "password"} {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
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

// accessName is a name that ends in a link that lets its holder in, in a
// credential, or in a reference another user can save as their own copy
// (Dropbox's copy reference), once the toolkit's prefix is dropped.
var accessName = regexp.MustCompile(`(^|_)((temp|temporary|signed|presigned|expiring|share|shared|sharing|setup|invite|magic)(_download)?_(link|links|url|urls|uri)|(access|refresh|session|bearer)_tokens?|copy_references?)$|(^|_)presigned(_|$)`)

// containerName is a read named for what holds the data or the key to it,
// whatever it answers: an export (its answer is the data, or a link that
// opens it with no sign-in, as Mailchimp's account export and HubSpot's CRM
// export status are), or a webhook (its answer is the hook's configuration,
// where a vendor keeps the secret its deliveries are signed with, as
// Cal.com's does). Read by name, it holds a call with no schema too; it
// also holds such reads that answer neither, which only asks once more. A
// guide's read mark doesn't lower it: an export answers the exported file,
// which the connection service stages behind a presigned link that opens
// with no sign-in, whatever the vendor's reference says it reads.
var containerName = regexp.MustCompile(`(^|_)(exports?|webhooks?)(_|$)`)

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
	return accessName.MatchString(name) || containerName.MatchString(name)
}

// forWhat is what a name says its result is for: GET_SIGNED_URL_FOR_UPLOAD.
var forWhat = regexp.MustCompile(`_(for|to)_[a-z0-9_]+$`)

// reviewedWrite: the app's reviewed guide marks the tool a write. A person
// checked it against the vendor's reference (Dropbox's temporary link is a
// read by the provider's mark, and its answer is only a link and the file's
// details, with the four hours in the words alone). So do KIFF's pinned rows
// that hand out access.
func reviewedWrite(toolkit, slug string) bool {
	same := func(w string) bool { return strings.EqualFold(w, slug) }
	return slices.ContainsFunc(guides.Writes(strings.ToLower(toolkit)), same) ||
		kiffHandsOut(toolkit, slug) ||
		slices.ContainsFunc(reviewedHeld[strings.ToLower(toolkit)], same)
}

// reviewedHeld are tools a person checked against the vendor's reference and
// found hand out access, that KIFF's pinned rows (kiffHandsOut) don't hold
// yet. Each says why it's planque's own, and goes once a KIFF row with
// hands_out holds it and the pin moves: TestPlanqueOnlyHoldsAreNamed fails on
// an entry KIFF's rows already hold. Like a guide's write, an entry only
// raises.
var reviewedHeld = map[string][]string{
	// Dropbox's file read, its two thumbnails, its preview and the file behind
	// a shared link are content-download routes in Dropbox's API spec: each
	// answers a file, which the connection service stages behind a presigned
	// link that opens with no sign-in, even for a link kept to the team or
	// behind a password. KIFF's pinned rows hold the zip download and not
	// these yet, so planque holds them.
	"dropbox": {
		"DROPBOX_READ_FILE",
		"DROPBOX_GET_THUMBNAIL",
		"DROPBOX_GET_THUMBNAIL_V2",
		"DROPBOX_GET_FILE_PREVIEW",
		"DROPBOX_GET_SHARED_LINK_FILE",
	},
	// Pipedrive's product images answer each image's public_url, a public
	// link with "a limited lifetime of 7 days" (Pipedrive's reference) that
	// opens the product image with no sign-in. KIFF's pinned rows hold the
	// file download and not this read yet, so planque holds it.
	// GitHub's secret scanning alert reads answer each leaked secret's
	// literal unless the call hides it; Cal.com's token refreshes answer a
	// managed user's new access and refresh tokens; Supabase's OAuth token
	// endpoint answers an access and a refresh token. Whoever holds what they
	// return acts with no sign-in until it's revoked. KIFF's pinned rows don't
	// hold them yet, so planque holds them. Cal.com's provider access token is
	// held by its name.
	"github": {
		"GITHUB_LIST_SECRET_SCANNING_ALERTS_FOR_A_REPOSITORY",
		"GITHUB_SECRET_SCANNING_GET_ALERT",
		"GITHUB_SECRET_SCANNING_LIST_ALERTS_FOR_ORG",
	},
	"cal": {
		"CAL_REFRESH_OAUTH_TOKEN_FOR_CLIENT_ID",
		"CAL_FORCE_REFRESH_USER_OAUTH_CLIENT",
	},
	"supabase": {
		"SUPABASE_EXCHANGE_OAUTH_TOKEN",
	},
	"pipedrive": {
		"PIPEDRIVE_GET_PRODUCT_IMAGES",
	},
	// WhatsApp's Flow assets answer each asset's download_url, in Meta's Flows
	// reference a CDN link to the Flow's flow.json that opens with no token
	// while it lasts. KIFF's pinned rows hold the Flow's preview link and the
	// media download and not this read yet, so planque holds it.
	"whatsapp": {
		"WHATSAPP_GET_FLOW_ASSETS",
	},
	// Deprecated tools are still served, so a Card can still name them. Each
	// of these answers what its twin answers, and KIFF's pinned rows hold the
	// twin and not this one yet, so planque holds it. Google Drive's and
	// Google Super's deprecated "Export or download a file" and long-running
	// download answer a staged file behind a presigned link that opens with no
	// sign-in, as their download twins do; Google Super's deprecated page
	// thumbnail returns "a thumbnail image URL", Slides' contentUrl, which
	// anyone holding it opens as the requester. Salesforce's file rendition
	// answers "a binary rendition of a Salesforce file, such as a PDF or
	// thumbnail", a staged file as its attachment download does.
	"googledrive": {
		"GOOGLEDRIVE_PARSE_FILE",
		"GOOGLEDRIVE_DOWNLOAD_FILE2",
	},
	"googlesuper": {
		"GOOGLESUPER_PARSE_FILE",
		"GOOGLESUPER_DOWNLOAD_FILE2",
		"GOOGLESUPER_PRESENTATIONS_PAGES_GET_THUMBNAIL",
	},
	"salesforce": {
		"SALESFORCE_DOWNLOAD_FILE_RENDITION",
	},
	// Wrike's attachment lists answer each attachment's public URL, which
	// opens the file with no sign-in, when asked with withUrls ("The link for
	// attachment from Wrike is valid for 24 hours from when you make the
	// request", Wrike's reference). KIFF holds them only by that argument
	// (hands_out_when), which planque can't see, so planque holds them.
	"wrike": {
		"WRIKE_GET_TASKS_ATTACHMENTS",
		"WRIKE_GET_FOLDERS_ATTACHMENTS",
		"WRIKE_LIST_ATTACHMENTS",
	},
	// Zoho's single-document reads answer the document itself when asked with
	// accept pdf ("json/ pdf/ html") or print ("Print the exported pdf"): a
	// file the connection service hands out as a presigned link that opens
	// with no sign-in, as the bulk prints KIFF already holds. KIFF can hold
	// them only by those arguments, which planque can't see, so planque holds
	// them.
	"zoho_books": {
		"ZOHO_BOOKS_GET_INVOICE",
		"ZOHO_BOOKS_GET_SALES_ORDER",
		"ZOHO_BOOKS_GET_CREDIT_NOTE",
	},
	"zoho_invoice": {
		"ZOHO_INVOICE_GET_INVOICE",
		"ZOHO_INVOICE_GET_CREDIT_NOTE",
	},
}

// UnreadOutput stands for a response schema the provider sent that couldn't
// be kept (too big, or not JSON). It isn't a JSON object, so AccessByResponse
// holds it, and it names no fields a call returns.
var UnreadOutput = json.RawMessage(`"unread"`)

// maxAccessVisits bounds the nodes one response schema's walk visits.
const maxAccessVisits = 500

// maxFacets bounds the schemas one property is read as (facets).
const maxFacets = 32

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
	// No schema (none, or null) says nothing, so it's no access. A schema
	// that isn't an object (malformed, an array, a bare true) can't be read,
	// and what wasn't read can't be said to let no one in: it's held.
	if t := bytes.TrimSpace(output); len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return false
	}
	var root map[string]any
	if json.Unmarshal(output, &root) != nil {
		return true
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
	// A schema too big to walk whole, or one that refers to a definition it
	// doesn't hold, is held as access: what wasn't read can't be said to let
	// no one in.
	visits, unread, seen := 0, false, map[string]bool{}
	// facets are the schemas a property can be: itself, what its $ref names,
	// and its anyOf, oneOf and allOf alternatives, followed to maxFacets
	// schemas. Its format, type and marks are read on each, so an optional
	// value ({"anyOf": [{"format": "password"}, {"type": "null"}]}) or one
	// defined by reference is read as what it is.
	facets := func(p map[string]any) []map[string]any {
		var out []map[string]any
		met := map[string]bool{}
		next := []map[string]any{p}
		for len(next) > 0 {
			f := next[0]
			next = next[1:]
			if f == nil {
				continue
			}
			if len(out) == maxFacets {
				unread = true
				break
			}
			out = append(out, f)
			// A reference it can't follow is held by walk, which meets it too.
			if ref, ok := f["$ref"].(string); ok && !met[ref] {
				met[ref] = true
				next = append(next, defs[ref])
			}
			for _, key := range []string{"anyOf", "oneOf", "allOf"} {
				alts, _ := f[key].([]any)
				for _, a := range alts {
					if am, ok := a.(map[string]any); ok {
						next = append(next, am)
					}
				}
			}
		}
		return out
	}
	var walk func(n map[string]any) bool
	walk = func(n map[string]any) bool {
		if n == nil {
			return false
		}
		if visits >= maxAccessVisits {
			unread = true
			return false
		}
		visits++
		// A reference is read where it points, and the node's own keys beside
		// it are read too: {"$ref": …, "properties": {"access_token": …}}.
		// Each definition is walked once: met again (a cycle, or a second
		// use), it has nothing new to say.
		if ref, ok := n["$ref"].(string); ok && !seen[ref] {
			seen[ref] = true
			if d, found := defs[ref]; !found {
				unread = true
			} else if walk(d) {
				return true
			}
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
			k := strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.ToLower(prop))
			if credentialProps[k] || credentialLink(k) {
				return true
			}
			for _, f := range facets(pm) {
				if markedCredential(f) {
					return true
				}
				if stringTyped(f) {
					link = link || isLink(k, f)
					token = token || strings.HasSuffix(k, "token") && !bookmark(k)
				}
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
	return walk(root) || unread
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
