package browser

import (
	"strings"
	"testing"
)

// A banner's name is cut at wallMax characters, counted as characters and
// not bytes, after its spaces are folded: a long name can't carry a page's
// words past the cut the tafs extension makes.
func TestABannersNameIsCutAtWallMaxCharacters(t *testing.T) {
	long := strings.Repeat("Ä", 200)
	if got := []rune(WallName(long)); len(got) != wallMax {
		t.Fatalf("a 200-character name came back at %d characters", len(got))
	}
	// One past the cut is cut: an off-by-one keeps 81.
	if got := []rune(WallName(strings.Repeat("ü", wallMax+1))); len(got) != wallMax {
		t.Fatalf("a %d-character name came back at %d characters", wallMax+1, len(got))
	}
	exact := strings.Repeat("ö", wallMax)
	if got := WallName(exact); got != exact {
		t.Fatalf("a name of exactly %d characters was changed: %q", wallMax, got)
	}
	if got := WallName("  Cookie\n\tpreferences  "); got != "Cookie preferences" {
		t.Fatalf("spaces not folded: %q", got)
	}
	// Folded first, then cut: the cut counts the folded name.
	spaced := strings.Repeat("a  ", 60)
	if got := []rune(WallName(spaced)); len(got) != wallMax {
		t.Fatalf("a spaced name came back at %d characters", len(got))
	}
}
