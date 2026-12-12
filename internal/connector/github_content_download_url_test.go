package connector

import (
	"slices"
	"testing"
)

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

// The README reads answer the same contents object, download_url and all,
// and the blob and tree reads, which answer no link, stay reads.
func TestAGitHubReadmeReadIsNoReadAndABlobReadStaysOne(t *testing.T) {
	for _, slug := range []string{"GITHUB_GET_A_REPOSITORY_README", "GITHUB_GET_A_REPOSITORY_README_FOR_A_DIRECTORY"} {
		if (Tool{Toolkit: "github", Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s is sent as a read, and its answer holds a no-sign-in link to a private file", slug)
		}
	}
	for _, slug := range []string{"GITHUB_GET_A_BLOB", "GITHUB_GET_A_TREE"} {
		if !(Tool{Toolkit: "github", Slug: slug, ReadOnly: true}).Reads() {
			t.Errorf("%s answers no link, and isn't a read", slug)
		}
	}
}

// A file's create or update answers the same contents object for the file it
// wrote. It's a write by its guide, and the reviewed entry keeps it one, so
// the list matches the gateway's.
func TestAGitHubFileWriteIsHeldLikeTheContentsRead(t *testing.T) {
	const slug = "GITHUB_CREATE_OR_UPDATE_FILE_CONTENTS"
	if !reviewedWrite("github", slug) {
		t.Errorf("%s isn't held", slug)
	}
	if !slices.Contains(reviewedHeld["github"], slug) {
		t.Errorf("%s isn't a reviewed entry beside the contents read", slug)
	}
}
