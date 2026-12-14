package planque

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// Zendesk's ticket and request comments answer each attachment's
// content_url, which opens the file with no sign-in unless the account turned
// on private attachments. Google Photos' list and search answer each media
// item's baseUrl, and its album reads each album's coverPhotoBaseUrl, pointing
// at the bytes. Each such read is held where KIFF doesn't ask, or its answer
// comes out without the link.
func TestACommentOrPhotoListReadPassesOnNoLinkThatOpensAFile(t *testing.T) {
	zendesk := `{"data":{"comments":[{"id":1,"body":"see the file","attachments":[{"id":2,"file_name":"invoice.pdf",` +
		`"content_url":"https://acme.zendesk.com/attachments/token/AbCdEf123/?name=invoice.pdf"}]}]},"successful":true}`
	photos := `{"data":{"mediaItems":[{"id":"m1","filename":"trip.jpg","baseUrl":"https://lh3.googleusercontent.com/lr/AFBm1_abc123"}],` +
		`"albums":[{"id":"a1","title":"Trip","coverPhotoBaseUrl":"https://lh3.googleusercontent.com/lr/AFBm1_cover9"}]},"successful":true}`
	for _, c := range []struct{ app, slug, answer, link, keep string }{
		{"zendesk", "ZENDESK_GET_TICKET_COMMENTS", zendesk, "AbCdEf123", "see the file"},
		{"zendesk", "ZENDESK_GET_REQUEST_COMMENTS", zendesk, "AbCdEf123", "see the file"},
		{"zendesk", "ZENDESK_GET_REQUESTS_COMMENT", zendesk, "AbCdEf123", "see the file"},
		{"googlephotos", "GOOGLEPHOTOS_LIST_MEDIA_ITEMS", photos, "AFBm1_", "trip.jpg"},
		{"googlephotos", "GOOGLEPHOTOS_SEARCH_MEDIA_ITEMS", photos, "AFBm1_", "trip.jpg"},
		{"googlephotos", "GOOGLEPHOTOS_GET_ALBUM", photos, "AFBm1_", "Trip"},
		{"googlephotos", "GOOGLEPHOTOS_LIST_ALBUMS", photos, "AFBm1_", "Trip"},
	} {
		tool := connector.Tool{Toolkit: c.app, Slug: c.slug, ReadOnly: true}
		if (&Server{}).managedUnproved("ten_floor", &tool) {
			continue // held on an account without KIFF's mark
		}
		out, ok := withoutLinks(c.app, c.slug, json.RawMessage(c.answer))
		if !ok {
			t.Errorf("%s: a JSON answer withheld", c.slug)
			continue
		}
		if strings.Contains(string(out), c.link) {
			t.Errorf("%s: sent as a read on an account without KIFF's mark, and a link that opens a file survives its answer", c.slug)
		}
		if !strings.Contains(string(out), c.keep) {
			t.Errorf("%s: the answer's own words went too: %s", c.slug, out)
		}
	}
}
