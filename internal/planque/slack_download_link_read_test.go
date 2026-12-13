package planque

import (
	"encoding/json"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Slack's and Slackbot's file download reads, in the connection service's own
// words: "Tool to download Slack file content and convert it to a publicly
// accessible URL." Whoever holds that URL opens the file with no Slack
// sign-in. The guide marks both read, and neither the names nor an answer
// that names the URL with no expiry beside it shows it: on an account without
// KIFF's mark, neither is sent as a read.
func TestASlackFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	schemas := []json.RawMessage{
		nil,
		json.RawMessage(`{"type":"object","properties":{"data":{"type":"object","properties":{"url":{"type":"string"},"name":{"type":"string"}}}}}`),
	}
	const ten = "ten_floor"
	marked := &Server{K4Tenants: map[string]bool{ten: true}, KIFFDenyTenants: map[string]bool{ten: true}}
	for _, c := range [][2]string{{"slack", "SLACK_DOWNLOAD_SLACK_FILE"}, {"slackbot", "SLACKBOT_DOWNLOAD_FILE"}} {
		for i, o := range schemas {
			tool := connector.Tool{Toolkit: c[0], Slug: c[1], ReadOnly: true, Output: o}
			if !(&Server{}).managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %d): sent on an account without KIFF's mark", c[1], i)
			}
			if marked.managedUnproved(ten, &tool) {
				t.Errorf("%s (schema %d): held on an account KIFF marks", c[1], i)
			}
		}
	}
}
