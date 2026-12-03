package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// A card number written in any decimal digits, with the separators pages and
// typesetting use or a page might slip in, shared with the owner's Chrome: kiff/tafs
// vectors/card-mask.json, vendored byte for byte. The extension's maskText
// reads the same file, so a card number one browser masks and the other
// shows fails one of the two suites.
const (
	cardMaskVectorPath = "testdata/card-mask.json"
	// cardMaskVectorSHA256 is the vendored file's hash: a copy edited here,
	// not taken again from kiff/tafs, fails.
	cardMaskVectorSHA256 = "d6e5a2e02be990fec050f09d18f556006ecf1dba5d005a87598ee2d417bea37f"
)

func TestMaskTextMatchesTheSharedVector(t *testing.T) {
	raw, err := os.ReadFile(cardMaskVectorPath)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != cardMaskVectorSHA256 {
		t.Fatalf("%s isn't the vendored copy (sha256 %x): take it again from kiff/tafs and update the hash", cardMaskVectorPath, sum)
	}
	var v struct {
		DigitZeros      []rune    `json:"digit_zeros"`
		SeparatorRanges [][2]rune `json:"separator_ranges"`
		Separators      []string  `json:"separators"`
		Cases           []struct {
			Name   string `json:"name"`
			Text   string `json:"text"`
			Masked string `json:"masked"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Cases) == 0 {
		t.Fatalf("the vector: %v, %d cases", err, len(v.Cases))
	}
	// The tables MaskText reads are the vector's, so both engines read the same
	// Unicode version's digits and separators.
	if !slices.Equal(digitZeros, v.DigitZeros) {
		t.Errorf("digitZeros isn't the vector's digit_zeros: generate mask_tables.go from it again")
	}
	if !slices.Equal(separatorRanges, v.SeparatorRanges) {
		t.Errorf("separatorRanges isn't the vector's separator_ranges: generate mask_tables.go from it again")
	}
	// Every digit of every block folds to its value, and nothing else is a digit.
	for _, z := range digitZeros {
		for d := rune(0); d <= 9; d++ {
			if got := digitOf(z + d); got != int(d) {
				t.Errorf("digitOf(%U) = %d, want %d", z+d, got, d)
			}
		}
	}
	for _, r := range separatorRanges {
		for c := r[0]; c <= r[1]; c++ {
			if digitOf(c) != -1 {
				t.Errorf("separator %U reads as a digit", c)
			}
		}
	}
	for _, c := range v.Cases {
		if got := MaskText(c.Text); got != c.Masked {
			t.Errorf("%s: MaskText(%q) = %q, want %q", c.Name, c.Text, got, c.Masked)
		}
	}
	// Each separator joins the groups of a card number, alone and three in a row.
	for _, sep := range v.Separators {
		for _, n := range []int{1, 3} {
			s := strings.Repeat(sep, n)
			in := "4242" + s + "4242" + s + "4242" + s + "4242"
			if got := MaskText(in); got != "•••• 4242" {
				t.Errorf("separator %q ×%d: %q", sep, n, got)
			}
		}
	}
}

// The runs are read in one pass: a million characters of digits and
// separators, the shape that would make a looser pattern slow, take well
// under a second, for each kind of digit and of separator.
func TestMaskTextIsLinearOnLongRuns(t *testing.T) {
	for _, unit := range []string{
		"4 ", "4\u00a0\u00a0", "4242 ", "4.", "4\n\n\n", // ASCII digits: space, no-break space, dot, line feed
		"\uff14\u3000",              // fullwidth, ideographic space (Zs)
		"\u0664\u2028",              // Arabic-Indic, line separator (Zl)
		"\u096a\u2013\u2014",        // Devanagari, en and em dash (Pd)
		"\U0001d7d2\u200b",          // mathematical bold, zero width space (Cf)
		"4\u0301\ufe0f\u20dd",       // combining marks (Mn, Me)
		"4\u200b\u200b\u200b\u200b", // four in a row: no run spans them
	} {
		long := strings.Repeat(unit, 1_000_000/len([]rune(unit)))
		start := time.Now()
		MaskText(long)
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%q repeated: %v", unit, took)
		} else {
			t.Logf("%q repeated to 1M characters: %v", unit, took)
		}
	}
}
