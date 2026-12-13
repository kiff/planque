package planque

import "testing"

// Zendesk's attachment read answers content_url, which opens the ticket's file
// with no sign-in unless the account requires sign-in for attachments.
func TestAZendeskTicketAttachmentReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "zendesk", "ZENDESK_GET_ATTACHMENT")
}

// LinkedIn's image and video reads answer downloadUrl, a signed public URL to
// the media with an expiry beside it.
func TestALinkedInMediaReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "linkedin", "LINKEDIN_GET_IMAGE", "LINKEDIN_GET_IMAGES", "LINKEDIN_GET_VIDEOS")
}
