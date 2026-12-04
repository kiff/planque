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

// A one-time code in a page's text, masked the same by planque, the owner's Chrome and tafs cloud: kiff/tafs
// runtime/test/fixtures/one-time-codes.json, vendored byte for byte.
const (
	oneTimeCodesPath = "testdata/one-time-codes.json"
	// oneTimeCodesSHA256 is the vendored file's hash: a copy edited here, not taken again from kiff/tafs, fails.
	oneTimeCodesSHA256 = "b26524e577dc70fdde07a12e10ac927d8177d0985b1243b884f2141460e33cef"
)

func TestMaskShownMasksOneTimeCodesAsTheSharedCases(t *testing.T) {
	raw, err := os.ReadFile(oneTimeCodesPath)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != oneTimeCodesSHA256 {
		t.Fatalf("%s isn't the vendored copy (sha256 %x): take it again from kiff/tafs and update the hash", oneTimeCodesPath, sum)
	}
	var cases struct {
		Masked [][2]string `json:"masked"`
		Kept   []string    `json:"kept"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases.Masked) == 0 || len(cases.Kept) == 0 {
		t.Fatalf("the cases: %v, %d masked, %d kept", err, len(cases.Masked), len(cases.Kept))
	}
	for _, c := range cases.Masked {
		if got := MaskShown(c[0], ""); got != c[1] {
			t.Errorf("MaskShown(%q) = %q, want %q", c[0], got, c[1])
		}
	}
	for _, text := range cases.Kept {
		if got := MaskShown(text, ""); got != text {
			t.Errorf("MaskShown(%q) = %q, want it kept", text, got)
		}
	}
}

func TestMaskShownReadsOneTimeCodesAsChrome(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		// Two groups, or one run of 4 to 8; a digit beside it, and it isn't one.
		{"verification code 1234 5678", "verification code [masked]"},
		{"verification code 1234 567", "verification code [masked]"},
		{"verification code 1234 56789", "verification code [masked] 56789"},
		{"verification code 123456789", "verification code 123456789"},
		{"verification code 123", "verification code 123"},
		// The first digits after the words, within 40 characters, a line break too.
		{"Your login code for Acme Inc. is below:\n\n482913", "Your login code for Acme Inc. is below:\n\n[masked]"},
		{"login code " + strings.Repeat("x", 41) + " 482913", "login code " + strings.Repeat("x", 41) + " 482913"},
		// A code that isn't one is passed over from its next character: 2fa starts a code of its own.
		{"verification code 2fa code 482913", "verification code 2fa code [masked]"},
		// Another kind of code, one white space before code; two, and it's read. A bare code is a word of its own.
		{"postal code: 75001", "postal code: 75001"},
		{"Postal code: 75001", "Postal code: 75001"},
		{"postal  code: 75001", "postal  code: [masked]"},
		{"zipcode: 75001", "zipcode: 75001"},
		{"your postal code: 75001", "your postal code: 75001"},
		// The digits first.
		{"1234 5678 is your Acme code", "[masked] is your Acme code"},
		{"1234 567890 is your Acme code", "1234 [masked] is your Acme code"},
		{"482913 is your\ncode", "482913 is your\ncode"},
		{"482913 ist ihr Einmalpasswort (password)", "[masked] ist ihr Einmalpasswort (password)"},
		// ſ and the Kelvin sign read as s and k, and as word characters, as JavaScript reads them.
		{"Paſscode 7731", "Paſscode [masked]"},
		{"tracKing code: 4821", "tracKing code: 4821"},
		{"ſecurity code 4821", "ſecurity code [masked]"},
		{"aſotp 4821", "aſotp 4821"},
		// An order's number stays, as the pay path reads it.
		{"Order #48213 is confirmed", "Order #48213 is confirmed"},
		{"Order code: 48213", "Order code: 48213"},
	} {
		if got := MaskShown(c.text, ""); got != c.want {
			t.Errorf("MaskShown(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

func TestMaskShownMasksABearerTokenAsChrome(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"Authorization: Bearer abcdefghij", "Authorization: Bearer [masked]"},
		{"Authorization:\nBearer abcdefghij", "Authorization:\nBearer [masked]"},
		{"Bearer abcdefghijklmnop ok", "Bearer [masked] ok"},
		{"Bearer\nabcdefghijklmnop", "Bearer\n[masked]"},
		{"Authorization: Bearer\nabcd1234EFGH5678", "Authorization: Bearer\n[masked]"},
		{"Bearer abcdefghij ok", "Bearer abcdefghij ok"},
		{"Bearer authentication is used", "Bearer authentication is used"},
		{"bearer abcdefghijklmnop", "bearer abcdefghijklmnop"},
		// The header is read 40 UTF-16 units back, as Chrome counts them.
		{"Authorization: " + strings.Repeat(" ", 18) + "Bearer abcdefghij", "Authorization: " + strings.Repeat(" ", 18) + "Bearer [masked]"},
		{"Authorization: " + strings.Repeat(" ", 26) + "Bearer abcdefghij", "Authorization: " + strings.Repeat(" ", 26) + "Bearer abcdefghij"},
		{"Authorization: \U0001F600" + strings.Repeat(" ", 23) + "Bearer abcdefghij", "Authorization: \U0001F600" + strings.Repeat(" ", 23) + "Bearer abcdefghij"},
	} {
		if got := MaskShown(c.text, ""); got != c.want {
			t.Errorf("MaskShown(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

func TestOneTimeCodesAndBearerTakeLinearTime(t *testing.T) {
	for _, unit := range []string{"verification code ", "2fa code 123456789 ", "code: 1 ", "1234 is your ", "Bearer abcdefghij "} {
		small, large := strings.Repeat(unit, 2000), strings.Repeat(unit, 16000)
		start := time.Now()
		MaskShown(small, "")
		a := time.Since(start)
		start = time.Now()
		MaskShown(large, "")
		if b := time.Since(start); b > 24*a+50*time.Millisecond {
			t.Errorf("%q: 8 times the text took %v against %v", unit, b, a)
		}
	}
}
