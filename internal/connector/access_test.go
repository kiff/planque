package connector

import (
	"encoding/json"
	"testing"
)

// What a call returns decides whether it hands out access: a link that lets its
// holder in, or a credential, read from the response schema; the description
// says so; or the name ends in one. Planted: without each rule, its cases read.
func TestAReadThatHandsOutAccessIsNoRead(t *testing.T) {
	plain := json.RawMessage(`{"type":"object","properties":{}}`)
	obj := func(props string) json.RawMessage {
		return json.RawMessage(`{"type":"object","properties":{` + props + `}}`)
	}
	for _, c := range []struct {
		why                 string
		toolkit, slug, desc string
		output              json.RawMessage
		access              bool
	}{
		// The response schema.
		{"a temporary download link (an attached file's)", "quickbooks", "QUICKBOOKS_GET_ATTACHABLE", "", obj(`"Attachable":{"type":"object","properties":{"FileName":{"type":"string"},"TempDownloadUri":{"type":"string"}}}`), true},
		{"a signed URL", "acme", "ACME_GET_FILE", "", obj(`"signed_url":{"type":"string"}`), true},
		{"a link beside how long it lasts", "acme", "ACME_GET_FILE", "", obj(`"url":{"type":"string"},"expiresAt":{"type":"string"}`), true},
		{"a token beside how long it lasts", "acme", "ACME_GET_INSTALLATION", "", obj(`"token":{"type":"string"},"expires_at":{"type":"string"}`), true},
		{"an access token", "acme", "ACME_GET_PROVIDER", "", obj(`"access_token":{"type":"string"}`), true},
		{"a share link in a list's items", "acme", "ACME_LIST_FILES", "", obj(`"files":{"type":"array","items":{"type":"object","properties":{"shareLink":{"type":"string"}}}}`), true},
		{"a signed URL by reference", "acme", "ACME_GET_FILE", "", json.RawMessage(`{"$ref":"#/$defs/F","$defs":{"F":{"type":"object","properties":{"presignedUrl":{"type":"string"}}}}}`), true},
		{"a link with no expiry", "github", "GITHUB_GET_AN_ISSUE", "", obj(`"html_url":{"type":"string"},"url":{"type":"string"}`), false},
		{"a page token", "googledrive", "GOOGLEDRIVE_LIST_FILES", "", obj(`"nextPageToken":{"type":"string"},"files":{"type":"array"}`), false},
		{"a bare token with no expiry", "acme", "ACME_LIST_ITEMS", "", obj(`"token":{"type":"string"}`), false},
		{"no schema", "gmail", "GMAIL_LIST_LABELS", "", nil, false},
		// The description.
		{"a temporary link, by its description", "acme", "ACME_GET_FILE_LINK_X", "Get a temporary link to stream content of a file. This link will expire in four hours.", plain, true},
		{"a signed URL, by its description", "acme", "ACME_GET_FILE", "Generates a signed URL for a private file.", plain, true},
		{"a link that expires, by its description", "acme", "ACME_GET_FILE", "Returns a download link for the file; the link expires after 15 minutes.", plain, true},
		{"an access token, by its description", "acme", "ACME_GET_PROVIDER", "Returns the provider's access token.", plain, true},
		{"a read's plain description", "gmail", "GMAIL_LIST_LABELS", "Lists all labels in the account.", plain, false},
		// The name, which only raises.
		{"a temporary link, by its name", "dropbox", "DROPBOX_GET_TEMPORARY_LINK", "", nil, true},
		{"a signed URL, by its name", "hubspot", "HUBSPOT_GET_FILE_SIGNED_URL", "", nil, true},
		{"a setup link, by its name", "agent_mail", "AGENT_MAIL_GET_DOMAIN_SETUP_LINK", "", nil, true},
		{"access tokens, by their name", "shopify", "SHOPIFY_GET_STOREFRONT_ACCESS_TOKENS", "", nil, true},
		{"shared links, by their name", "dropbox", "DROPBOX_LIST_SHARED_LINKS", "", nil, true},
		{"a file read through a shared link", "dropbox", "DROPBOX_GET_SHARED_LINK_FILE", "", nil, false},
		{"a link's metadata", "dropbox", "DROPBOX_GET_SHARED_LINK_METADATA", "", nil, false},
		{"an item read through a sharing URL", "one_drive", "ONE_DRIVE_GET_DRIVE_ITEM_BY_SHARING_URL", "", nil, false},
	} {
		if got := HandsOutAccess(c.toolkit, c.slug, c.desc, c.output); got != c.access {
			t.Errorf("%s (%s): hands out access %v, want %v", c.why, c.slug, got, c.access)
		}
	}
}

// Reads, the one place every layer reads, says no for a tool that hands out
// access, whatever the provider's read-only mark and a read's name.
func TestReadsSaysNoForAToolThatHandsOutAccess(t *testing.T) {
	for _, tl := range []Tool{
		{Toolkit: "dropbox", Slug: "DROPBOX_GET_TEMPORARY_LINK", ReadOnly: true},
		{Toolkit: "hubspot", Slug: "HUBSPOT_GET_FILE_SIGNED_URL", ReadOnly: true},
		{Toolkit: "quickbooks", Slug: "QUICKBOOKS_GET_ATTACHABLE", ReadOnly: true, Output: json.RawMessage(`{"type":"object","properties":{"TempDownloadUri":{"type":"string"}}}`)},
	} {
		if tl.Reads() {
			t.Errorf("%s: a read", tl.Slug)
		}
	}
	if !(Tool{Toolkit: "quickbooks", Slug: "QUICKBOOKS_GET_ATTACHABLE", ReadOnly: true}).Reads() {
		t.Error("QUICKBOOKS_GET_ATTACHABLE with no schema: not a read")
	}
}

// A schema whose definitions each reference the others is walked within a
// bound, never forever.
func TestAnAccessWalkIsBounded(t *testing.T) {
	cyc := json.RawMessage(`{"$ref":"#/$defs/A","$defs":{"A":{"type":"object","properties":{"b":{"$ref":"#/$defs/B"}}},"B":{"type":"object","properties":{"a":{"$ref":"#/$defs/A"}}}}}`)
	if HandsOutAccess("acme", "ACME_GET_X", "", cyc) {
		t.Error("a cycle with no access in it hands out access")
	}
}
