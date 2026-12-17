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

// The hosted browser's pictures sentence is the owner's words, in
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

// The kept record and the look are two sentences in every language
// (the owner's split, 14 Dec): the kept one names 30 days, KIFF and whose
// choice it is on top of ChromeShots' kept sentences, and the look one is
// ChromeShots' own last sentence, so the look's words don't change.
func TestEveryLanguageSplitsTheKeptPicturesFromTheLook(t *testing.T) {
	for lang, a := range approvals {
		if a.ChromeKept == "" || a.ChromeLook == "" {
			t.Errorf("%s: no kept or no look sentence", lang)
			continue
		}
		if !strings.HasSuffix(a.ChromeShots, a.ChromeLook) {
			t.Errorf("%s: the look sentence isn't ChromeShots' own: %q", lang, a.ChromeLook)
			continue
		}
		kept := strings.TrimSpace(strings.TrimSuffix(a.ChromeShots, a.ChromeLook))
		if !strings.HasPrefix(a.ChromeKept, kept) || len(a.ChromeKept) <= len(kept)+20 {
			t.Errorf("%s: the kept sentence isn't ChromeShots' kept sentences and whose choice it is: %q", lang, a.ChromeKept)
		}
		if !strings.Contains(a.ChromeKept, "30") || !strings.Contains(a.ChromeKept, "KIFF") || !strings.Contains(a.ChromeKept, "Chrome") {
			t.Errorf("%s: the kept sentence names no 30 days, KIFF or that Chrome: %q", lang, a.ChromeKept)
		}
		if strings.Contains(a.ChromeLook, "30") || strings.Contains(a.ChromeKept, a.ChromeShots) {
			t.Errorf("%s: the look holds the kept record, or the kept sentence still holds the old words whole", lang)
		}
		if out := fmt.Sprintf(a.ChromeTailF, a.ChromeKept+" "+a.ChromeLook); strings.Contains(out, "%!") {
			t.Errorf("%s: %q", lang, out)
		}
	}
	en := approvals["en"]
	if en.ChromeKept != "For each step that acts, it takes one screenshot of the page just before, with password, card and code fields hidden, and none on a bank, payment or other sensitive site. KIFF keeps it for 30 days under that step in the taf's Activity. These screenshots are taken and kept only while the person who paired that Chrome chooses to keep them and no admin has turned them off. Turning them off deletes the ones kept." {
		t.Errorf("the English kept sentence changed: %q", en.ChromeKept)
	}
}
