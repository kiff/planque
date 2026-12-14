package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// stagedFileHeldWithoutKIFFsMark: a read whose answer is a staged file, with
// its no-sign-in link, is never sent as a plain read on an account without
// KIFF's mark, read-only or not.
func stagedFileHeldWithoutKIFFsMark(t *testing.T, toolkit, slug string) {
	t.Helper()
	for _, ro := range []bool{false, true} {
		tool := connector.Tool{Toolkit: toolkit, Slug: slug, ReadOnly: ro}
		if !(&Server{}).managedUnproved("ten_floor", &tool) {
			t.Errorf("%s (read-only %v): sent with no hold on an account without KIFF's mark, and it answers a staged file's link", slug, ro)
		}
	}
}

func TestAGmailAttachmentReadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "gmail", "GMAIL_GET_ATTACHMENT")
}

func TestAGoogleSuperGmailAttachmentReadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "googlesuper", "GOOGLESUPER_GET_ATTACHMENT")
}

func TestAZendeskCustomObjectAttachmentDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "zendesk", "ZENDESK_DOWNLOAD_CUSTOM_OBJECT_RECORD_ATTACHMENT")
}

func TestAGooglePhotosMediaDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "googlephotos", "GOOGLEPHOTOS_GET_MEDIA_ITEM_DOWNLOAD")
}

func TestAGoogleSuperPhotosMediaDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "googlesuper", "GOOGLESUPER_GET_MEDIA_ITEM_DOWNLOAD")
}

func TestATeamsDriveItemDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "microsoft_teams", "MICROSOFT_TEAMS_DOWNLOAD_DRIVE_ITEM")
}

func TestATeamsSharedDriveItemDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "microsoft_teams", "MICROSOFT_TEAMS_DOWNLOAD_SHARED_DRIVE_ITEM")
}

func TestATeamsChannelHostedContentDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "microsoft_teams", "MICROSOFT_TEAMS_DOWNLOAD_CHANNEL_MESSAGE_HOSTED_CONTENT")
}

func TestATeamsChatHostedContentDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "microsoft_teams", "MICROSOFT_TEAMS_DOWNLOAD_CHAT_MESSAGE_HOSTED_CONTENT")
}

func TestATeamsMeetingRecordingDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "microsoft_teams", "MICROSOFT_TEAMS_GET_MEETING_RECORDING_CONTENT")
}

func TestAnOutlookAttachmentDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "outlook", "OUTLOOK_DOWNLOAD_OUTLOOK_ATTACHMENT")
}

func TestAnOutlookGroupPostAttachmentDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "outlook", "OUTLOOK_DOWNLOAD_GROUP_POST_ATTACHMENT")
}

func TestAnOutlookProfilePhotoDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "outlook", "OUTLOOK_DOWNLOAD_PROFILE_PHOTO")
}

func TestAStripeFileContentsDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "stripe", "STRIPE_DOWNLOAD_FILE_CONTENTS")
}

func TestAStripeQuotePDFDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "stripe", "STRIPE_DOWNLOAD_QUOTE_PDF")
}

func TestASevdeskInvoicePDFDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "sevdesk", "SEVDESK_DOWNLOAD_INVOICE_PDF")
}

func TestAWrikeAttachmentDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "wrike", "WRIKE_GET_ATTACHMENTS_DOWNLOAD")
}

func TestASalesforceFileContentReadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "salesforce", "SALESFORCE_GET_FILE_CONTENT")
}

// Batch 66: the twins of GITHUB_GET_REPOSITORY_CONTENT and
// OUTLOOK_DOWNLOAD_PROFILE_PHOTO that answer the same staged file.

func TestAGitHubRawRepositoryContentReadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "github", "GITHUB_GET_RAW_REPOSITORY_CONTENT")
}

func TestAOutlookContactPhotoDownloadIsHeldWithoutKIFFsMark(t *testing.T) {
	stagedFileHeldWithoutKIFFsMark(t, "outlook", "OUTLOOK_GET_ME_CONTACT_PHOTO")
}
