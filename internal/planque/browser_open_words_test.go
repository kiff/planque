package planque

import (
	"strings"
	"testing"

	"github.com/kiff/planque/internal/words"
)

// Opening a page, or a checkout, sends requests a site acts on, so the
// owner's text never calls browse_open, browse_read or browse_checkout "reads only".
// Every browser call opens its URL first, a read included, on either driver.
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
	// Every call opens its URL first, a read included.
	if !strings.Contains(text, "• Read a page: opens pages; it fills in and sends nothing itself\n") {
		t.Errorf("browse_read isn't worded as opening pages:\n%s", text)
	}
	for _, lang := range []string{"de", "fr", "ja"} {
		w := words.Approve(lang)
		// The title is planque's own, in the owner's language.
		if got := browserText(w, q); !strings.Contains(got, w.TitleOpen+": "+w.OpensPages) || strings.Contains(got, w.TitleOpen+": "+w.ReadsOnly+"\n") {
			t.Errorf("%s: browse_open isn't worded with OpensPages:\n%s", lang, got)
		}
	}
	// The owner's Chrome opens a read's URL too (firstPage), so it's the same.
	c := q
	c.Browser = &BrowserRequest{Driver: DriverExtension, Sites: []string{"otto.de"}, ChromeName: "Chrome"}
	if got := browserText(words.Approve("en"), c); !strings.Contains(got, "• Read a page: opens pages; it fills in and sends nothing itself\n") {
		t.Errorf("the owner's Chrome words a read as reads only:\n%s", got)
	}
}
