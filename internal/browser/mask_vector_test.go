package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// A card number written with the separators pages and typesetting use, or in
// fullwidth digits, shared with the owner's Chrome: kiff/tafs
// vectors/card-mask.json, vendored byte for byte. The extension's maskText
// reads the same file, so a card number one browser masks and the other
// shows fails one of the two suites.
const (
	cardMaskVectorPath = "testdata/card-mask.json"
	// cardMaskVectorSHA256 is the vendored file's hash: a copy edited here,
	// not taken again from kiff/tafs, fails.
	cardMaskVectorSHA256 = "8f7bebe6823eef0cac2dd319c28f95eb533b819f0f638626c5a4b3d392ce5ebe"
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
		Separators []string `json:"separators"`
		Cases      []struct {
			Name   string `json:"name"`
			Text   string `json:"text"`
			Masked string `json:"masked"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Cases) == 0 {
		t.Fatalf("the vector: %v, %d cases", err, len(v.Cases))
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
// under a second.
func TestMaskTextIsLinearOnLongRuns(t *testing.T) {
	for _, unit := range []string{"4 ", "4  ", "４　", "4242 "} {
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
