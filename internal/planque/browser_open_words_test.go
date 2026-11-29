package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/words"
)

// Opening a page, or a checkout, sends requests a site acts on, so the
// owner's text never calls browse_open or browse_checkout "reads only".
// Reading a page still does.
func TestOpeningAPageIsNeverWordedAsReadsOnly(t *testing.T) {
	q := Request{
		Browser: &BrowserRequest{Sites: []string{"otto.de"}},
		Tools: []ToolRequest{
			{Tool: browseOpen, Name: "browse_open_x", Title: "Open a page", ReadOnly: true},
			{Tool: browseRead, Name: "browse_read_x", Title: "Read a page", ReadOnly: true},
			{Tool: browseCheckout, Name: "browse_checkout_x", Title: "Read a checkout", ReadOnly: true},
		},
	}
	text := browserText(words.Approve("en"), q)
	if !strings.Contains(text, "• Open a page: opens pages; it fills in and sends nothing itself\n") {
		t.Errorf("browse_open isn't worded as opening pages:\n%s", text)
	}
	if strings.Contains(text, "Open a page: reads only") {
		t.Errorf("browse_open is worded as reads only, even with read_only set:\n%s", text)
	}
	if !strings.Contains(text, "• Read a checkout: opens pages; it fills in and sends nothing itself\n") {
		t.Errorf("browse_checkout isn't worded as opening pages:\n%s", text)
	}
	if !strings.Contains(text, "• Read a page: reads only\n") {
		t.Errorf("browse_read lost its reads-only line:\n%s", text)
	}
	for _, lang := range []string{"de", "fr", "ja"} {
		w := words.Approve(lang)
		if got := browserText(w, q); !strings.Contains(got, "Open a page: "+w.OpensPages) || strings.Contains(got, "Open a page: "+w.ReadsOnly+"\n") {
			t.Errorf("%s: browse_open isn't worded with OpensPages:\n%s", lang, got)
		}
	}
}
