package planque

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/profile"
	"github.com/kiff/planque/internal/words"
)

// A browser's open, read and checkout each open the address they're given
// first, so each can act on a site (a link that unsubscribes, confirms or adds
// to a cart): planque's profile names them writes that open pages, exactly as
// KIFF's own vector does (kiff/cloud's browser-pages.json), so the card says
// "opens pages", never "changes nothing".
func TestABrowsersOpenReadAndCheckoutOpenPagesAsKIFFsVectorSays(t *testing.T) {
	b := &BrowserRequest{Sites: []string{"mediamarkt.de", "otto.de"}, Currency: "EUR"}
	_, tools, raw, msg := browserAsk(b, []ToolRequest{{Tool: browseOpen}, {Tool: browseRead}, {Tool: browseCheckout}}, false, false, false, false)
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
	got, tools, raw, msg := browserAsk(b, asked, false, false, false, false)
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

// A pay's amount is planque's signed block for it, never a read: the profile
// says checkout_block, in minor units at the currency's ISO 4217 exponent, and
// no tool is anyone's amount lookup, so the connection meets no lookup test.
func TestABrowserPaysAmountIsItsCheckoutBlock(t *testing.T) {
	for currency, scale := range map[string]int{"EUR": 2, "JPY": 0, "KWD": 3} {
		b := &BrowserRequest{Sites: []string{"shop.example"}, Currency: currency}
		_, tools, raw, msg := browserAsk(b, []ToolRequest{{Tool: browseCheckout}, {Tool: browsePay}}, false, false, true, false)
		if raw == nil {
			t.Fatalf("%s: the ask was refused: %s", currency, msg)
		}
		p, err := profile.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		var pay *profile.Operation
		for i := range p.Operations {
			if p.Operations[i].Tool == browsePay {
				pay = &p.Operations[i]
			}
		}
		want := profile.Amount{From: "checkout_block", Format: "integer_minor", Scale: scale, Unit: currency}
		if pay == nil || pay.Amount == nil || !reflect.DeepEqual(*pay.Amount, want) || !pay.AskEachCall {
			t.Fatalf("%s: the pay's amount: %+v", currency, pay)
		}
		for _, tool := range tools {
			if tool.AmountLookup != nil || tool.UnitLookup != nil {
				t.Errorf("%s: %s names a lookup", currency, tool.Tool)
			}
		}
	}
	// A currency ISO lists no minor unit for: no pay.
	if _, _, raw, msg := browserAsk(&BrowserRequest{Sites: []string{"shop.example"}, Currency: "XAU"}, []ToolRequest{{Tool: browseCheckout}, {Tool: browsePay}}, false, false, true, false); raw != nil || !strings.Contains(msg, "ISO 4217") {
		t.Errorf("XAU: %s", msg)
	}
}
