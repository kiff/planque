package connector

import "testing"

// GitHub's contents read answers download_url beside a file's details. For a
// private repository that URL carries its own token and answers the file to
// anyone holding it, with no sign-in (checked on a private repository: two
// GETs with no credential both answered 200); GitHub's reference says only
// that "download URLs expire and are meant to be used just once". Like the
// Copilot reports' download links, neither the shape (no expiry beside it)
// nor the name shows it, so it's a reviewed hold. The test fails until a
// call of it is never sent as a read.
func TestAGitHubContentsReadThatAnswersItsDownloadURLIsNoRead(t *testing.T) {
	tool := Tool{Toolkit: "github", Slug: "GITHUB_GET_REPOSITORY_CONTENT", ReadOnly: true}
	if tool.Reads() {
		t.Error("GITHUB_GET_REPOSITORY_CONTENT is sent as a read, and its answer holds a no-sign-in link to a private file")
	}
}
