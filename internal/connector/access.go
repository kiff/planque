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
// read the app's reviewed guide marks read stays one (reviewedRead).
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
	return accessName.MatchString(name) || containerName.MatchString(name) && !reviewedRead(toolkit, slug)
}

// reviewedRead: the app's reviewed guide marks the tool a read. A person
// checked what it answers against the vendor's reference, so a name that
// only says what kind of thing it reads (containerName) doesn't outweigh it.
func reviewedRead(toolkit, slug string) bool {
	return slices.ContainsFunc(guides.Reads(strings.ToLower(toolkit)), func(r string) bool { return strings.EqualFold(r, slug) })
}

// forWhat is what a name says its result is for: GET_SIGNED_URL_FOR_UPLOAD.
var forWhat = regexp.MustCompile(`_(for|to)_[a-z0-9_]+$`)

// reviewedWrite: the app's reviewed guide marks the tool a write. A person
// checked it against the vendor's reference (Dropbox's temporary link is a
// read by the provider's mark, and its answer is only a link and the file's
// details, with the four hours in the words alone).
func reviewedWrite(toolkit, slug string) bool {
	same := func(w string) bool { return strings.EqualFold(w, slug) }
	return slices.ContainsFunc(guides.Writes(strings.ToLower(toolkit)), same) ||
		slices.ContainsFunc(reviewedHeld[strings.ToLower(toolkit)], same)
}

// reviewedHeld are tools a person checked against the vendor's reference and
// found hand out access, which the app's generated guide doesn't list yet, so
// its adapted guide can't mark them a write (a guide names only tools its
// generated guide has). Each entry moves to its app's guide, as a write, once
// the guide is generated with it. Like a guide's write, an entry only raises.
var reviewedHeld = map[string][]string{
	// GitHub's Copilot usage reports answer download_links: the reports are
	// "made available for download through signed URLs with a limited
	// expiration time" (GitHub's REST reference), and the users reports hold
	// each person's engagement. The schema names no expiry and the names no
	// link, so neither the shape nor the name shows it.
	"github": {
		"GITHUB_COPILOT_ORGANIZATION_USAGE_METRICS",
		"GITHUB_COPILOT_ORGANIZATION_USERS_USAGE_METRICS",
		"GITHUB_COPILOT_ORGANIZATION_ONE_DAY_USAGE_METRICS",
		"GITHUB_COPILOT_ORGANIZATION_USERS_ONE_DAY_USAGE_METRICS",
		"GITHUB_COPILOT_ORGANIZATION_REPOS_ONE_DAY_REPORT",
		"GITHUB_COPILOT_ORGANIZATION_USER_TEAMS_ONE_DAY_REPORT",
		// The contents read answers download_url beside a file's details. For
		// a private repository it carries its own token and answers the file
		// with no sign-in (two GETs with no credential both answered 200);
		// GitHub's reference says only that "download URLs expire and are
		// meant to be used just once". No expiry beside it, and the name
		// doesn't show it. The README reads answer the same contents object.
		"GITHUB_GET_REPOSITORY_CONTENT",
		"GITHUB_GET_A_REPOSITORY_README",
		"GITHUB_GET_A_REPOSITORY_README_FOR_A_DIRECTORY",
		// A file's create or update answers the same object for the file it
		// wrote. It's a write already, so this only keeps the list the same
		// as the gateway's.
		"GITHUB_CREATE_OR_UPDATE_FILE_CONTENTS",
	},
	// A Stripe file link's url is "the publicly accessible URL to download
	// the file" (Stripe's file link reference): anyone holding it reads the
	// file, with no sign-in. Retrieving or listing file links answers it, and
	// only a schema that sets url beside expires_at shows it by shape, so the
	// hold doesn't hang on the provider's schema. A File object answers its
	// links too ("a list of file links that point at this file", returned
	// by default), each with that public url, so the file reads are held
	// beside them.
	"stripe": {
		"STRIPE_GET_FILE_LINKS_LINK",
		"STRIPE_LIST_FILE_LINKS",
		"STRIPE_GET_FILES_FILE",
		"STRIPE_LIST_FILES",
		// A finalized invoice answers hosted_invoice_url, "the URL for the
		// hosted invoice page, which allows customers to view and pay an
		// invoice", and invoice_pdf, the link to download its PDF; anyone
		// holding the page sees the customer's name, address and amounts and
		// pays it, for up to 120 days. A charge answers receipt_url, which
		// opens its receipt with no sign-in for 30 days (Stripe's invoice and
		// charge references). The links sit beside the object's details with
		// no expiry, so no response shape shows them.
		"STRIPE_GET_INVOICES_INVOICE",
		"STRIPE_LIST_INVOICES",
		"STRIPE_SEARCH_INVOICES",
		"STRIPE_RETRIEVE_CHARGE",
		"STRIPE_LIST_CHARGES",
		"STRIPE_SEARCH_CHARGES",
		// An open Checkout Session answers its url, the hosted payment page:
		// with no sign-in it shows the amount, the line items and the email,
		// and anyone holding it can pay. Its line items answer no url.
		"STRIPE_RETRIEVE_CHECKOUT_SESSION",
		"STRIPE_LIST_CHECKOUT_SESSIONS",
		// A credit note answers pdf, "the link to download the PDF of the
		// credit note", on the same hosted pages as an invoice's PDF. Holding
		// it only adds an ask, and the gateway holds both reads the same way.
		"STRIPE_GET_CREDIT_NOTES_ID",
		"STRIPE_LIST_CREDIT_NOTES",
	},
	// Google Analytics' measurement protocol secrets list answers each
	// secret's secretValue, which Google says to pass as the Measurement
	// Protocol's api_secret when sending hits to the secret's property: its
	// holder writes events into the property. The list needs only
	// analytics.readonly, and secretValue reads as no credential field.
	// Google Slides' page thumbnail (presentations.pages.getThumbnail)
	// answers contentUrl, which Google says "has a default lifetime of 30
	// minutes" and is "tagged with the account of the requester. Anyone with
	// the URL effectively accesses the image as the original requester." No
	// expiry field beside it shows it's temporary.
	"googlesuper": {
		"GOOGLESUPER_LIST_MEASUREMENT_PROTOCOL_SECRETS",
		"GOOGLESUPER_GET_PRESENTATION_PAGE_THUMBNAIL",
		"GOOGLESUPER_GET_PAGE_THUMBNAIL2",
	},
	"googledrive": {
		"GOOGLEDRIVE_GET_PRESENTATION_PAGE_THUMBNAIL",
	},
	// Agent Mail's file and attachment reads answer download_url, a "Signed
	// HTTPS CDN URL to download the attachment bytes" until expires_at: it
	// opens with no sign-in. The shape rule sees it only when the schema names
	// both; with none, or a data-only one, nothing did. (Its message
	// attachment read is a write in the adapted guide.)
	"agent_mail": {
		"AGENT_MAIL_GET_FILE",
		"AGENT_MAIL_GET_THREAD_ATTACHMENT",
		"AGENT_MAIL_GET_DRAFT_ATTACHMENT",
	},
	// Analytics' own app answers the same secrets.
	"google_analytics": {
		"GOOGLE_ANALYTICS_LIST_MEASUREMENT_PROTOCOL_SECRETS",
	},
	// Supabase's API keys reads answer each key's api_key, and with reveal the
	// secret keys themselves, which Supabase's guide says give "full access to
	// your project's data, bypassing Row Level Security". Supabase's own
	// schema shows it, but the catalog serves only a generic data object.
	// Its PostgREST settings answer the project's jwt_secret, which Supabase
	// says signs "the anon and service_role keys, all user access tokens":
	// its holder makes a token for any role.
	"supabase": {
		"SUPABASE_GET_PROJECT_API_KEY",
		"SUPABASE_GET_PROJECT_API_KEYS",
		"SUPABASE_GET_PROJECT_POSTGREST_CONFIG",
		// The auth config answers the SMTP password (smtp_pass), the sign-in
		// providers' client secrets and the auth hooks' secrets: its holder
		// sends mail as the project, or signs in as its providers.
		"SUPABASE_GET_AUTH_CONFIG",
	},
	// Cal.com's Stripe connect URL is an OAuth link: whoever completes it
	// connects their Stripe account as the team's, so payments go to it.
	"cal": {
		"CAL_GET_STRIPE_CONNECT_URL",
		// A private link's bookingUrl is the "full booking URL for this
		// private link", and Cal.com's help says "anyone with a private URL
		// can use it while it is valid": a booking the owner meant to ration,
		// for invite-only sessions or limited offers. Reading the links
		// answers it, with no expiry the shape shows.
		"CAL_GET_PRIVATE_LINKS",
		"CAL_GET_EVENT_TYPE_PRIVATE_LINKS",
	},
	// A file's no-sign-in download link: Asana's attachment reads answer
	// download_url, a signed storage link "only valid for two minutes from
	// the time of retrieval" (its permanent_url needs a sign-in);
	// monday.com's assets answer public_url, valid for an hour, which "will
	// allow users without a monday.com user profile to see the file
	// directly"; Airtable's attachment info answers download URLs that "can
	// be opened in a browser without Airtable access" until they expire. As
	// with Wrike's, neither the name nor a schema with no expiry beside the
	// link shows it.
	"asana": {
		"ASANA_GET_ATTACHMENT",
		"ASANA_GET_TASK_ATTACHMENTS",
	},
	"monday": {
		"MONDAY_GET_ASSETS",
	},
	"airtable": {
		"AIRTABLE_GET_ATTACHMENT_INFO",
	},
	// Figma's image-fills read answers "URLs at which the images may be
	// downloaded", which "expire after no more than 14 days": signed storage
	// links that open with no Figma sign-in. The answer is a map of image
	// refs to strings, so no shape or name rule sees a link. (Its render
	// read, which answers the same kind of link for 30 days, is a write in
	// the adapted guide.)
	"figma": {
		"FIGMA_GET_IMAGE_FILLS",
	},
	// Zoom's Get a Meeting and Get a Webinar answer start_url, the host's
	// start link, signed afresh with the host's zak token on each read:
	// "anyone with the start url with the Zak token can start the meeting"
	// (a Zoom staffer, on Zoom's developer forum), as its host, with no
	// sign-in. Neither the name nor a schema without start_url shows it.
	"zoom": {
		"ZOOM_GET_A_MEETING",
		"ZOOM_GET_A_WEBINAR",
	},
	// Discord's webhook reads answer each webhook's token, which Discord says
	// is "the secure token of the webhook": POST /webhooks/{id}/{token} needs
	// nothing else, so its holder posts as the webhook. Its invite lists
	// answer invite codes, each "a code that when used, adds a user to a
	// guild": a join link.
	"discordbot": {
		"DISCORDBOT_LIST_CHANNEL_WEBHOOKS",
		"DISCORDBOT_GET_GUILD_WEBHOOKS",
		"DISCORDBOT_GET_WEBHOOK",
		"DISCORDBOT_LIST_CHANNEL_INVITES",
		"DISCORDBOT_LIST_GUILD_INVITES",
	},
	// A Shopify draft order answers invoice_url, "the link to the checkout,
	// which is sent to the customer in the invoice email" (Shopify's
	// DraftOrder reference): whoever holds it opens the checkout with no
	// sign-in, sees the lines and prices, and pays. It sits beside the draft's
	// details with no expiry, so no response shape shows it.
	"shopify": {
		"SHOPIFY_GET_DRAFT_ORDER",
		"SHOPIFY_LIST_DRAFT_ORDERS",
		// An abandoned checkout answers abandonedCheckoutUrl, "the URL for the
		// buyer to recover their checkout", which merchants send to customers
		// to resume their purchase, with the buyer's details beside it.
		"SHOPIFY_GET_ABANDONMENT",
		"SHOPIFY_GET_ABANDONMENT_BY_ABANDONED_CHECKOUT_ID",
		// A finished bulk operation answers url, a signed download link to
		// the whole export (orders, customers) that opens with no sign-in for
		// a week. Its field names no expiry, so no shape rule sees it.
		"SHOPIFY_GET_BULK_OPERATION",
		"SHOPIFY_LIST_BULK_OPERATIONS",
		"SHOPIFY_QUERY_CURRENT_BULK_OPERATION",
	},
	// Wrike's attachment URL is a public link that opens the file with no
	// sign-in, for as long as it lasts. Its attachment lists answer the same
	// link when asked with withUrls ("The link for attachment from Wrike is
	// valid for 24 hours from when you make the request", Wrike's reference),
	// and planque can't see the call's arguments, so they're held too.
	"wrike": {
		"WRIKE_GET_ATTACHMENTS_URL",
		"WRIKE_GET_TASKS_ATTACHMENTS",
		"WRIKE_GET_FOLDERS_ATTACHMENTS",
		"WRIKE_LIST_ATTACHMENTS",
	},
	// Sentry's client keys answer each DSN, its secret part included, which
	// lets its holder send events into the project; its repository tokens
	// let their holder upload to it.
	"sentry": {
		"SENTRY_LIST_AN_ORGANIZATION_S_CLIENT_KEYS",
		"SENTRY_RETRIEVE_PROJECT_KEYS_BY_ORG_AND_PROJECT",
		"SENTRY_RETRIEVE_PROJECT_KEY_DETAILS",
		"SENTRY_RETRIEVE_PAGINATED_REPOSITORY_TOKENS",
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
