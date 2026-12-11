package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"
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
	cardMaskVectorSHA256 = "97d67c1080736e40fdeb635f38a563d9d2130c203dcf825785fdb855e5748f54"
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

// The runs are read in one pass: for each kind of digit and of separator, a
// million characters of digits and separators (the shape that would make a
// looser pattern slow) take about ten times what a hundred thousand take: a
// pass that rereads a run takes ×100 for ten times the text. The ratio holds
// in every build; the time bound (a million characters under two seconds)
// only without the race detector, which slows MaskText about five times, so
// it's the bound for the build planque runs.
// Each size's fastest of a few tries is kept, so one pause doesn't either.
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
		// The best of a few timings, measured again up to maskLinearRounds
		// times while the ratio is over the bound: a busy machine (another
		// package's Chromium in the same go test) slows one round, while a
		// pass that isn't linear is over the bound every round.
		var took [2]time.Duration
		var ratio float64
		for round := 0; round < maskLinearRounds; round++ {
			for i, n := range []int{100_000, 1_000_000} {
				long := strings.Repeat(unit, n/len([]rune(unit)))
				for try := 0; try < []int{3, 2}[i]; try++ {
					start := time.Now()
					MaskText(long)
					if d := time.Since(start); try == 0 || d < took[i] {
						took[i] = d
					}
				}
			}
			if ratio = float64(took[1]) / float64(took[0]); ratio <= maskLinearRatio {
				break
			}
		}
		switch {
		case ratio > maskLinearRatio:
			t.Errorf("%q repeated: 100k characters %v, 1M %v: ×%.1f, more than ×%v", unit, took[0], took[1], ratio, maskLinearRatio)
		case !raceBuild && took[1] > 2*time.Second:
			t.Errorf("%q repeated to 1M characters: %v, more than 2s", unit, took[1])
		default:
			t.Logf("%q repeated: 100k characters %v, 1M %v: ×%.1f", unit, took[0], took[1], ratio)
		}
	}
}

// maskLinearRatio is the most a million characters may take against a
// hundred thousand: ten for one pass, with room for the machine's noise.
const maskLinearRatio = 15

// maskLinearRounds is how many times a unit over the bound is measured again
// before it fails.
const maskLinearRounds = 3

// Every decimal digit and separator Go's own Unicode tables know is in
// MaskText's, so a Go release that knows more fails here first, rather than
// reading a card written in its new digits as plain text: the tables are then
// written again from the newer Unicode, in both engines.
func TestTheMaskTablesHoldGoUnicode(t *testing.T) {
	separator := []*unicode.RangeTable{unicode.Z, unicode.Pd, unicode.Cf, unicode.M}
	inRanges := func(r rune) bool {
		i := sort.Search(len(separatorRanges), func(i int) bool { return separatorRanges[i][1] >= r })
		return i < len(separatorRanges) && separatorRanges[i][0] <= r
	}
	missing := 0
	for r := rune(0); r <= unicode.MaxRune && missing < 10; r++ {
		if unicode.Is(unicode.Nd, r) && digitOf(r) < 0 {
			t.Errorf("Go's Unicode %s: digit %U isn't in digitZeros", unicode.Version, r)
			missing++
		}
		if unicode.IsOneOf(separator, r) && !inRanges(r) {
			t.Errorf("Go's Unicode %s: separator %U isn't in separatorRanges", unicode.Version, r)
			missing++
		}
	}
}
