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

// TestLiveClassCount counts, per toolkit, the tools the provider lists under
// each of planque's own classes (connector.Classify), held ones included: the
// count a change to the class hold carries in its Blast. Run only by hand,
// with the key in the environment: COMPOSIO_API_KEY, and KIFF_COUNT_TOOLKITS
// the toolkits, comma-separated. It prints counts only, never a tool's name.
func TestLiveClassCount(t *testing.T) {
	key, list := os.Getenv("COMPOSIO_API_KEY"), os.Getenv("KIFF_COUNT_TOOLKITS")
	if key == "" || list == "" {
		t.Skip("a hand-run count: COMPOSIO_API_KEY and KIFF_COUNT_TOOLKITS unset")
	}
	// The hold off for this count alone, so every listed tool is classed.
	was := connector.HoldClasses
	connector.HoldClasses = false
	t.Cleanup(func() { connector.HoldClasses = was })
	c := &Client{HTTP: &http.Client{Timeout: 30 * time.Second}, Secret: func(context.Context) (string, error) { return key, nil }}
	ctx := context.Background()
	for _, toolkit := range strings.Split(list, ",") {
		toolkit = strings.TrimSpace(toolkit)
		counts := map[connector.Class]int{}
		total, skipped, cursor := 0, 0, ""
		for range 50 {
			page, err := c.Tools(ctx, toolkit, cursor)
			if err != nil {
				t.Fatalf("%s: the provider's list: %v", toolkit, err)
			}
			skipped += page.Skipped
			for _, tl := range page.Items {
				counts[connector.Classify(tl)]++
				total++
			}
			if page.Next == "" || page.Next == cursor {
				break
			}
			cursor = page.Next
		}
		var parts []string
		for class, n := range counts {
			parts = append(parts, fmt.Sprintf("%s %d", class, n))
		}
		slices.Sort(parts)
		fmt.Printf("%s: %d tools (%d not read); %s\n", toolkit, total, skipped, strings.Join(parts, ", "))
	}
}
