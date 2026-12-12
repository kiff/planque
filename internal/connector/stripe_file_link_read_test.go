package connector

import "testing"

// A Stripe file link's url is "the publicly accessible URL to download the
// file" (Stripe's file link reference): anyone holding it reads the file,
// with no sign-in. Retrieving or listing file links answers that url. Only a
// response schema that sets url beside expires_at shows it by shape, and a
// tool with no schema shows nothing, so it's a reviewed hold, as the
// Copilot reports' download links are. The test fails until neither read is
// sent as a read, whatever schema the provider gives.
func TestAStripeFileLinkReadIsNoRead(t *testing.T) {
	for _, slug := range []string{"STRIPE_GET_FILE_LINKS_LINK", "STRIPE_LIST_FILE_LINKS"} {
		tool := Tool{Toolkit: "stripe", Slug: slug, ReadOnly: true}
		if tool.Reads() {
			t.Errorf("%s is sent as a read, and its answer holds a file's public download link", slug)
		}
	}
}

// A File object answers its links by default ("a list of file links that
// point at this file"), each with its public url, so the file reads are no
// reads either. Downloading a file's contents answers its bytes, not a link.
func TestAStripeFileReadThatAnswersItsLinksIsNoRead(t *testing.T) {
	for _, slug := range []string{"STRIPE_GET_FILES_FILE", "STRIPE_LIST_FILES"} {
		if (Tool{Toolkit: "stripe", Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s is sent as a read, and its answer holds the file's public links", slug)
		}
	}
}
