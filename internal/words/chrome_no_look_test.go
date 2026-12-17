package words

import (
	"strings"
	"testing"
)

// Every language that words the owner's Chrome says that the AI sees no
// screenshot, for a grant whose kept record is said without the look: never
// empty, never the look itself, and never naming a number or KIFF's keeping,
// which are the kept record's to say.
func TestEveryLanguageSaysTheAISeesNoScreenshot(t *testing.T) {
	n := 0
	for lang, a := range approvals {
		if a.ChromeLook == "" {
			continue
		}
		n++
		switch {
		case a.ChromeNoLook == "":
			t.Errorf("%s: no ChromeNoLook", lang)
		case a.ChromeNoLook == a.ChromeLook || strings.Contains(a.ChromeLook, a.ChromeNoLook):
			t.Errorf("%s: ChromeNoLook is the look's words", lang)
		case strings.Contains(a.ChromeNoLook, "30") || strings.Contains(a.ChromeNoLook, "KIFF"):
			t.Errorf("%s: ChromeNoLook says what the kept record says: %q", lang, a.ChromeNoLook)
		}
	}
	if n < len(Languages) {
		t.Fatalf("only %d languages word the owner's Chrome", n)
	}
}
