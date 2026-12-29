package planque

import (
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// A page that keeps what it shows after its address's # (a region, a tab): the taf reads every part whose name isn't a
// credential's, the others hidden one by one. With a sign-in's token among them each part's value is hidden. Either way
// the address it was given opens the same place again within the hour. Later it's refused, and the refusal says that the
// page opens without that part.
func TestAnAddressIsReadValueByValueAfterItsHash(t *testing.T) {
	const plain = "https://shop.example/forecast/"
	for name, c := range map[string]struct{ place, masked string }{
		"a place": {
			plain + "#area_type=offices&area_code=130000",
			plain + "#area_type=offices&area_code=%5Bmasked%5D",
		},
		"a token beside it": {
			plain + "#area_type=offices&area_code=130000&access_token=SECRET9",
			plain + "#area_type=%5Bmasked%5D&area_code=%5Bmasked%5D&access_token=%5Bmasked%5D",
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBrowserEnv(t)
			g := e.connect()
			e.b.Pages = map[string]browser.Page{
				plain:   {URL: c.place, Title: "Forecast", Text: "Tokyo: rain"},
				c.place: {URL: c.place, Title: "Forecast", Text: "Tokyo: rain, opened at its place"},
			}

			out, sc := e.call(g, browseOpen, map[string]any{"url": plain})
			page, _ := sc["page"].(map[string]any)
			if code(sc) != "" || page["url"] != c.masked || strings.Contains(out, "130000") || strings.Contains(out, "SECRET9") {
				t.Fatalf("the page's address is told as %v: %s", page["url"], out)
			}
			if out, sc = e.call(g, browseOpen, map[string]any{"url": c.masked}); code(sc) != "" || !strings.Contains(out, "opened at its place") {
				t.Fatalf("the address it was given doesn't open its place again: %s", out)
			}

			late := time.Now().Add(maskedKept + time.Minute)
			for u, says := range map[string]bool{c.masked: true, plain + "?code=%5Bmasked%5D#tab=2": false} {
				out, sc = e.callAt(g, "run_late", late, browseOpen, map[string]any{"url": u})
				if code(sc) != CodeMaskedAddress || strings.Contains(out, "without what stands after its #") != says {
					t.Errorf("%s past the hour: %s", u, out)
				}
			}
		})
	}
}

// What the taf itself wrote in an address comes back in the answer as it wrote it, whichever tool reads the page. What
// the page wrote beside it stays hidden, and that address, as it was told, opens the page again.
func TestATafReadsItsOwnAddressBack(t *testing.T) {
	const (
		sent = "https://shop.example/forecast?area_code=130000"
		page = sent + "&code=SECRET9"
		told = sent + "&code=%5Bmasked%5D"
	)
	e := newBrowserEnv(t)
	g := e.connect()
	e.b.Pages = map[string]browser.Page{
		sent: {URL: page, Title: "Forecast", Text: "Tokyo: rain"},
		page: {URL: page, Title: "Forecast", Text: "Tokyo: rain, opened again"},
	}
	at := func(sc map[string]any) any {
		if p, ok := sc["page"].(map[string]any); ok {
			return p["url"]
		}
		return sc["url"]
	}
	for _, tool := range []string{browseOpen, browseRead, browseCheckout} {
		if out, sc := e.call(g, tool, map[string]any{"url": sent}); code(sc) != "" || at(sc) != told || strings.Contains(out, "SECRET9") {
			t.Errorf("%s: %v: %s", tool, at(sc), out)
		}
	}
	if out, sc := e.call(g, browseOpen, map[string]any{"url": told}); code(sc) != "" || !strings.Contains(out, "opened again") || at(sc) != told {
		t.Errorf("the address it was told: %s", out)
	}
	// Another address of that site gives nothing of the first one back.
	e.b.Pages["https://shop.example/"] = browser.Page{URL: page, Title: "Forecast"}
	if out, sc := e.call(g, browseOpen, map[string]any{"url": "https://shop.example/"}); code(sc) != "" || strings.Contains(out, "130000") {
		t.Errorf("a page that went there by itself: %s", out)
	}
}

// What the browser says that a page wrote into its own address is told whole, whichever tool reads the page, and that
// address opens the same place again. What's kept of the page, and a link's address, have it hidden as before.
func TestWhatAPageWroteInItsAddressIsToldWhole(t *testing.T) {
	const (
		plain  = "https://shop.example/forecast"
		place  = plain + "#area_type=offices&area_code=130000"
		beside = plain + "/b"
		both   = beside + "#area_code=130000&access_token=SECRET9"
	)
	hidden := browser.AnswerURL(place)
	e := newBrowserEnv(t)
	g := e.connect()
	wrote := []string{"area_code=130000"}
	e.b.Pages = map[string]browser.Page{
		plain:  {URL: hidden, At: place, Wrote: wrote, Title: "Forecast", Text: "Tokyo: rain", Links: []browser.Link{{Ref: "l1", Label: "Tokyo", URL: hidden, At: place}}},
		place:  {URL: hidden, At: place, Title: "Forecast", Text: "Tokyo: rain, opened at its place"},
		beside: {URL: browser.AnswerURL(both), At: both, Wrote: wrote, Title: "Forecast", Text: "Tokyo: rain"},
	}
	at := func(sc map[string]any) any {
		if p, ok := sc["page"].(map[string]any); ok {
			return p["url"]
		}
		return sc["url"]
	}
	for _, tool := range []string{browseOpen, browseRead, browseCheckout} {
		out, sc := e.call(g, tool, map[string]any{"url": plain})
		if code(sc) != "" || at(sc) != place || strings.Contains(out, `"wrote"`) {
			t.Errorf("%s: %v: %s", tool, at(sc), out)
		}
	}
	if out, sc := e.call(g, browseOpen, map[string]any{"url": place}); code(sc) != "" || !strings.Contains(out, "opened at its place") || at(sc) != place {
		t.Errorf("the address it was told: %s", out)
	}
	if out, sc := e.call(g, browseOpen, map[string]any{"url": beside}); at(sc) != beside+"#area_code=130000&access_token=%5Bmasked%5D" || strings.Contains(out, "SECRET9") {
		t.Errorf("one beside it: %v", at(sc))
	}
}
