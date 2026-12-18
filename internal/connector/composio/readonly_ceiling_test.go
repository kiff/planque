package composio

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
)

// TestLiveReadOnlyCeiling says, per Google app, which read-only scopes its
// managed sign-in can ask for: what a direct Connect (ScopeReadOnly) would
// sign in with. Run only by hand, with COMPOSIO_API_KEY and
// KIFF_COUNT_TOOLKITS (comma-separated) in the environment. It prints scope
// names only.
func TestLiveReadOnlyCeiling(t *testing.T) {
	key, list := os.Getenv("COMPOSIO_API_KEY"), os.Getenv("KIFF_COUNT_TOOLKITS")
	if key == "" || list == "" {
		t.Skip("a hand-run read: COMPOSIO_API_KEY and KIFF_COUNT_TOOLKITS unset")
	}
	c := &Client{HTTP: &http.Client{Timeout: 30 * time.Second}, Secret: func(context.Context) (string, error) { return key, nil }}
	for _, slug := range strings.Split(list, ",") {
		slug = strings.TrimSpace(slug)
		ceiling, _, err := c.ceiling(context.Background(), connector.App{Slug: slug, Managed: true, AuthScheme: "OAUTH2"})
		if err != nil {
			fmt.Printf("%s: no managed ceiling (%v)\n", slug, err)
			continue
		}
		short := func(ss []string) string {
			out := make([]string, 0, len(ss))
			for _, s := range ss {
				out = append(out, strings.TrimPrefix(s, "https://www.googleapis.com/auth/"))
			}
			return strings.Join(out, " ")
		}
		read := slices.DeleteFunc(slices.Clone(ceiling), func(s string) bool { return !slices.Contains(readOnlyScopes, s) })
		fmt.Printf("%s: read-only %d [%s]; ceiling %d [%s]\n", slug, len(read), short(read), len(ceiling), short(ceiling))
	}
}
