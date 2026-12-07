package words

import (
	"fmt"
	"strings"
	"testing"
)

// The Chrome tail with pictures off is the words owners already approved,
// and with them on says what the Privacy page says: in every language.
func TestEveryLanguageSaysWhetherTheChromeKeepsPictures(t *testing.T) {
	for lang, a := range approvals {
		if a.ChromeNoShots == "" || a.ChromeShots == "" || strings.Count(a.ChromeTailF, "%s") != 1 {
			t.Errorf("%s: missing a pictures sentence", lang)
			continue
		}
		for _, s := range []string{a.ChromeNoShots, a.ChromeShots} {
			if out := fmt.Sprintf(a.ChromeTailF, s); strings.Contains(out, "%!") || !strings.Contains(out, s) {
				t.Errorf("%s: %q", lang, out)
			}
		}
		if !strings.Contains(a.ChromeShots, "30") || !strings.Contains(a.ChromeShots, "KIFF") {
			t.Errorf("%s: the pictures sentence names no 30 days or no KIFF: %q", lang, a.ChromeShots)
		}
	}
	if got := fmt.Sprintf(approvals["en"].ChromeTailF, approvals["en"].ChromeNoShots); got != "\nIt works with the sign-ins already in that Chrome, and never sees a password, a card number, a code or a cookie. It takes no screenshots. Each step is sent only with KIFF's permit for that exact call. Disconnecting, or unpairing that Chrome, stops it at once." {
		t.Errorf("the English tail with pictures off changed: %q", got)
	}
}

// The hosted browser's pictures sentence is the owner's 7 Dec words, in
// every language, and says what the Privacy page says: 30 days, KIFF.
func TestEveryLanguageSaysTheHostedBrowserKeepsPictures(t *testing.T) {
	for lang, a := range approvals {
		if a.HostedShots == "" {
			t.Errorf("%s: no hosted pictures sentence", lang)
			continue
		}
		if !strings.Contains(a.HostedShots, "30") || !strings.Contains(a.HostedShots, "KIFF") || a.HostedShots == a.ChromeShots {
			t.Errorf("%s: the hosted pictures sentence names no 30 days or no KIFF, or is Chrome's: %q", lang, a.HostedShots)
		}
	}
}
