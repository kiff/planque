package planque

import (
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// A page that keeps what it shows after its address's # (a region, a tab): the taf reads every part whose name isn't a
// credential's, the others hidden one by one, and the address it was given opens the same place again within the hour.
// Later it's refused, and the refusal says that the page opens without that part.
func TestAnAddressIsReadValueByValueAfterItsHash(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	const plain = "https://shop.example/forecast/"
	const place = plain + "#area_type=offices&area_code=130000&access_token=SECRET9"
	e.b.Pages = map[string]browser.Page{
		plain: {URL: place, Title: "Forecast", Text: "Tokyo: rain"},
		place: {URL: place, Title: "Forecast", Text: "Tokyo: rain, opened at its place"},
	}

	out, sc := e.call(g, browseOpen, map[string]any{"url": plain})
	masked := plain + "#area_type=offices&area_code=%5Bmasked%5D&access_token=%5Bmasked%5D"
	page, _ := sc["page"].(map[string]any)
	if code(sc) != "" || page["url"] != masked || strings.Contains(out, "130000") || strings.Contains(out, "SECRET9") {
		t.Fatalf("the page's address is told as %v: %s", page["url"], out)
	}
	if out, sc = e.call(g, browseOpen, map[string]any{"url": masked}); code(sc) != "" || !strings.Contains(out, "opened at its place") {
		t.Fatalf("the address it was given doesn't open its place again: %s", out)
	}

	late := time.Now().Add(maskedKept + time.Minute)
	for u, says := range map[string]bool{masked: true, plain + "?code=%5Bmasked%5D#tab=2": false} {
		out, sc = e.callAt(g, "run_late", late, browseOpen, map[string]any{"url": u})
		if code(sc) != CodeMaskedAddress || strings.Contains(out, "without what stands after its #") != says {
			t.Errorf("%s past the hour: %s", u, out)
		}
	}
}
