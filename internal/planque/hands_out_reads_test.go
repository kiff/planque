package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// heldOnlyWhereKIFFAsks checks each tool, marked read-only by the provider, is
// never sent as a read on an account without KIFF's mark, and goes to KIFF on
// one it marks.
func heldOnlyWhereKIFFAsks(t *testing.T, toolkit string, slugs ...string) {
	t.Helper()
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, s := range slugs {
		tool := connector.Tool{Toolkit: toolkit, Slug: s, ReadOnly: true}
		if !(&Server{}).managedUnproved(ten, &tool) {
			t.Errorf("%s: sent as a read on an account without KIFF's mark", s)
		}
		if marked.managedUnproved(ten, &tool) {
			t.Errorf("%s: held on an account KIFF marks", s)
		}
	}
}

// QuickBooks' query reads take a free query in QuickBooks' own language that
// nothing holds to their entity: select * from Attachable answers each
// attachment's TempDownloadUri, which opens the file for whoever holds it,
// signed in or not. The change feed answers the same for Attachable.
func TestAQuickBooksFreeQueryGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "quickbooks",
		"QUICKBOOKS_GET_CHANGED_ENTITIES", "QUICKBOOKS_LIST_DEPARTMENTS", "QUICKBOOKS_QUERY_ACCOUNT",
		"QUICKBOOKS_QUERY_ACCOUNTS", "QUICKBOOKS_QUERY_BILLS", "QUICKBOOKS_QUERY_CUSTOMERS",
		"QUICKBOOKS_QUERY_ENTITIES", "QUICKBOOKS_QUERY_ESTIMATES", "QUICKBOOKS_QUERY_INVOICES",
		"QUICKBOOKS_QUERY_ITEMS", "QUICKBOOKS_QUERY_VENDORS")
}

// Dropbox's temporary upload link lets whoever holds it upload a file into
// the account with no sign-in, for up to four hours.
func TestADropboxTemporaryUploadLinkGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "dropbox", "DROPBOX_GET_TEMPORARY_UPLOAD_LINK")
}

// Agent Mail's raw message answers a download_url for the message's raw
// source that opens it to whoever holds it until it expires, with no sign-in.
func TestAnAgentMailRawMessageGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "agent_mail", "AGENT_MAIL_GET_RAW_MESSAGE")
}

// OneDrive's item versions answer each version's download URL (no sign-in,
// about an hour), and the tool takes no select to leave it out.
func TestAOneDriveVersionsReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "one_drive", "ONE_DRIVE_GET_ITEM_VERSIONS")
}

// Slack's RTM connect answers a WebSocket URL that streams the workspace's
// messages and events to whoever opens it, with no sign-in.
func TestASlackRTMConnectGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "slack", "SLACK_RTM_CONNECT")
}
