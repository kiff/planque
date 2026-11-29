package planque

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/words"
)

// A browser's open, read and checkout each open the address they're given
// first, so each can act on a site (a link that unsubscribes, confirms or adds
// to a cart): planque's profile names them writes that open pages, exactly as
// KIFF's own vector does (kiff/cloud's browser-pages.json), so the card says
// "opens pages", never "changes nothing".
func TestABrowsersOpenReadAndCheckoutOpenPagesAsKIFFsVectorSays(t *testing.T) {
	b := &BrowserRequest{Sites: []string{"mediamarkt.de", "otto.de"}, Currency: "EUR"}
	_, tools, raw, msg := browserAsk(b, []ToolRequest{{Tool: browseOpen}, {Tool: browseRead}, {Tool: browseCheckout}}, false, false, false)
	if raw == nil {
		t.Fatalf("the ask was refused: %s", msg)
	}
	var mine struct {
		Operations []map[string]any `json:"operations"`
	}
	if err := json.Unmarshal(raw, &mine); err != nil {
		t.Fatal(err)
	}
	vector, err := os.ReadFile("../profile/testdata/browser-pages.json")
	if err != nil {
		t.Fatal(err)
	}
	var kiff struct {
		Operations []map[string]any `json:"operations"`
	}
	if err := json.Unmarshal(vector, &kiff); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(mine.Operations, kiff.Operations) {
		t.Fatalf("planque's operations\n%v\nKIFF's vector\n%v", mine.Operations, kiff.Operations)
	}
	// The connection's tools agree with the profile: none of the three is
	// registered read-only, or KIFF's gateway refuses the profile (fits).
	for _, tool := range tools {
		if tool.ReadOnly {
			t.Errorf("%s is registered read-only", tool.Tool)
		}
	}
}

// What a browser tool is, and what it's called, are planque's: a read-only
// flag or a title the ask sends is overridden, never refused and never shown.
// The owner's words say each of the three opens pages, in planque's titles.
func TestABrowserToolsFlagAndTitleArePlanques(t *testing.T) {
	b := &BrowserRequest{Sites: []string{"otto.de"}, Currency: "EUR"}
	asked := []ToolRequest{
		{Tool: browseOpen, Title: "Open a page on your sites", ReadOnly: true},
		{Tool: browseRead, Title: "Read a page and take a screenshot", ReadOnly: true},
		{Tool: browseCheckout, ReadOnly: true},
	}
	got, tools, raw, msg := browserAsk(b, asked, false, false, false)
	if raw == nil {
		t.Fatalf("an ask that marks them read-only was refused: %s", msg)
	}
	want := map[string]string{browseOpen: "Open a page", browseRead: "Read a page", browseCheckout: "Read a checkout"}
	for _, tool := range tools {
		if tool.ReadOnly || tool.Title != want[tool.Tool] {
			t.Errorf("%s: read-only %v, title %q; want planque's %q, not read-only", tool.Tool, tool.ReadOnly, tool.Title, want[tool.Tool])
		}
	}
	q := Request{Browser: got, Tools: tools}
	text := browserText(words.Approve("en"), q)
	for _, line := range []string{"• Open a page: " + words.Approve("en").OpensPages, "• Read a page: " + words.Approve("en").OpensPages, "• Read a checkout: " + words.Approve("en").OpensPages} {
		if !strings.Contains(text, line) {
			t.Errorf("the words lack %q:\n%s", line, text)
		}
	}
	for _, never := range []string{"screenshot", "reads only", "your sites"} {
		if strings.Contains(text, never) {
			t.Errorf("the words say %q:\n%s", never, text)
		}
	}
	// In another language, the titles are that language's own.
	fr := browserText(words.Approve("fr"), q)
	if !strings.Contains(fr, words.Approve("fr").TitleRead) || strings.Contains(fr, "Read a page") {
		t.Errorf("French words:\n%s", fr)
	}
}

// A pay's amount is read from the checkout it pays, and the checkout opens a
// page, so it isn't read-only: on planque's own browser grant that exact pair
// is allowed as an amount lookup. A vendor's tools that share the names, or any
// other write named as the lookup, are refused as before.
func TestOnlyABrowserGrantsCheckoutMayBeAPaysAmountLookup(t *testing.T) {
	lookup := &kiff.UnitLookup{Tool: browseCheckout, Argument: "url", Path: "total"}
	tools := func(check string, readOnly bool) []ToolRequest {
		return []ToolRequest{
			{Tool: check, Name: check, Title: "Read a checkout", ReadOnly: readOnly},
			{Tool: browsePay, Name: browsePay, Title: "Pay a checkout", AmountArg: "amount", ResourceArg: "url",
				AmountLookup: &kiff.UnitLookup{Tool: check, Argument: lookup.Argument, Path: lookup.Path}},
		}
	}
	if r := checkLookups(tools(browseCheckout, false), true); r != nil {
		t.Fatalf("a browser grant's pay checked by its checkout: %+v", r)
	}
	if r := checkLookups(tools(browseCheckout, false), false); r == nil {
		t.Fatal("a vendor's browse_pay and browse_checkout took the browser's exception")
	}
	if r := checkLookups(tools(browseRead, false), true); r == nil {
		t.Fatal("browse_read was allowed as a pay's amount lookup")
	}
	if r := checkLookups(tools(browseCheckout, true), false); r != nil {
		t.Fatalf("a read-only lookup, as before: %+v", r)
	}
}
