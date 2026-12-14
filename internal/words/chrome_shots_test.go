package words

import (
	"fmt"
	"strings"
	"testing"
)

// The Chrome tail says, in every language, the look (by the account's AI
// consent) and then the record, which says what the Privacy page says:
// 30 days, KIFF.
func TestEveryLanguageSaysWhetherTheChromeKeepsPictures(t *testing.T) {
	for lang, a := range approvals {
		if a.ChromeLook == "" || a.ChromeNoLook == "" || a.ChromeRecord == "" || strings.Count(a.ChromeTailF, "%s") != 1 {
			t.Errorf("%s: missing a look or record sentence", lang)
			continue
		}
		// Which look a grant was approved with is read from its words
		// (signedLook), so neither may hold the other, nor the record.
		if strings.Contains(a.ChromeLook, a.ChromeNoLook) || strings.Contains(a.ChromeNoLook, a.ChromeLook) ||
			strings.Contains(a.ChromeRecord, a.ChromeLook) || strings.Contains(a.ChromeRecord, a.ChromeNoLook) {
			t.Errorf("%s: one look or record sentence holds another", lang)
		}
		for _, look := range []string{a.ChromeLook, a.ChromeNoLook} {
			if out := fmt.Sprintf(a.ChromeTailF, look+" "+a.ChromeRecord); strings.Contains(out, "%!") || !strings.Contains(out, look) || !strings.Contains(out, a.ChromeRecord) {
				t.Errorf("%s: %q", lang, out)
			}
		}
		if !strings.Contains(a.ChromeRecord, "30") || !strings.Contains(a.ChromeRecord, "KIFF") {
			t.Errorf("%s: the record sentence names no 30 days or no KIFF: %q", lang, a.ChromeRecord)
		}
	}
	en := approvals["en"]
	if got := fmt.Sprintf(en.ChromeTailF, en.ChromeNoLook+" "+en.ChromeRecord); got != "\nIt works with the sign-ins already in that Chrome, and never sees a password, a card number, a code or a cookie. The AI sees no screenshot of the page. If the person who paired that Chrome turned on step pictures, it takes one screenshot just before each step that acts, with password, card and code fields hidden and none on a bank, payment or other sensitive site. KIFF keeps it for 30 days under that step in the taf's Activity, for that person and the account's managers. It never pictures anyone's own browsing. Each step is sent only with KIFF's permit for that exact call. Disconnecting, or unpairing that Chrome, stops it at once." {
		t.Errorf("the English tail with no look changed: %q", got)
	}
}

// The hosted browser's pictures sentence is the owner's words, in
// every language, and says what the Privacy page says: 30 days, KIFF.
func TestEveryLanguageSaysTheHostedBrowserKeepsPictures(t *testing.T) {
	for lang, a := range approvals {
		if a.HostedShots == "" {
			t.Errorf("%s: no hosted pictures sentence", lang)
			continue
		}
		if !strings.Contains(a.HostedShots, "30") || !strings.Contains(a.HostedShots, "KIFF") || a.HostedShots == a.ChromeRecord {
			t.Errorf("%s: the hosted pictures sentence names no 30 days or no KIFF, or is Chrome's: %q", lang, a.HostedShots)
		}
	}
}
