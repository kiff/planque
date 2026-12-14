package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// The signed-in gist list answers every gist of the account, secret ones
// included, each with links that open with no sign-in (proved on a test
// account). With no KIFF mark nothing asks for it, so planque holds it, as
// it holds GITHUB_GET_GIST.
func TestTheSignedInGistListIsHeldWithoutKIFFsMark(t *testing.T) {
	for _, ro := range []bool{false, true} {
		tool := connector.Tool{Toolkit: "github", Slug: "GITHUB_LIST_GISTS_FOR_THE_AUTHENTICATED_USER", ReadOnly: ro}
		if !(&Server{}).managedUnproved("ten_floor", &tool) {
			t.Errorf("read-only %v: sent with no hold on an account without KIFF's mark, and it answers secret gists' links", ro)
		}
	}
}
