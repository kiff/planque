package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// A gist read answers the gist's own links: html_url, git_pull_url and each
// file's raw_url. GitHub's docs on secret gists: "Secret gists aren't
// private. If you send the URL of a secret gist to a friend, they'll be able
// to see it." So a secret gist's link opens it, and every later revision, with
// no sign-in. Such a read is held where KIFF doesn't ask, or its answer comes
// out without the secret gist's links.
const secretGistAnswer = `{"data":{"id":"aa5a315d61ae9438b18d","public":false,` +
	`"html_url":"https://gist.github.com/aa5a315d61ae9438b18d",` +
	`"git_pull_url":"https://gist.github.com/aa5a315d61ae9438b18d.git",` +
	`"files":{"notes.md":{"filename":"notes.md","raw_url":"https://gist.githubusercontent.com/someone/aa5a315d61ae9438b18d/raw/1f2e/notes.md","content":"Q1 plan"}}},` +
	`"successful":true}`

func TestASecretGistReadPassesOnNoLinkThatOpensIt(t *testing.T) {
	for _, slug := range []string{"GITHUB_GET_GIST", "GITHUB_GET_GIST_REVISION"} {
		tool := connector.Tool{Toolkit: "github", Slug: slug, ReadOnly: true}
		if (&Server{}).managedUnproved("ten_floor", &tool) {
			continue // held on an account without KIFF's mark
		}
		out, ok := withoutLinks("github", slug, json.RawMessage(secretGistAnswer))
		if !ok {
			t.Errorf("%s: a JSON answer withheld", slug)
			continue
		}
		if strings.Contains(string(out), "aa5a315d61ae9438b18d/raw") || strings.Contains(string(out), "gist.github.com/aa5a315d61ae9438b18d") {
			t.Errorf("%s: sent as a read on an account without KIFF's mark, and a secret gist's link survives its answer", slug)
		}
		if !strings.Contains(string(out), "Q1 plan") {
			t.Errorf("%s: the gist's content went too: %s", slug, out)
		}
	}
}
