package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// A one-time code in a page's text, masked the same by planque, the owner's Chrome and tafs cloud: kiff/tafs
// runtime/test/fixtures/one-time-codes.json, vendored byte for byte.
const (
	oneTimeCodesPath = "testdata/one-time-codes.json"
	// oneTimeCodesSHA256 is the vendored file's hash: a copy edited here, not taken again from kiff/tafs, fails.
	oneTimeCodesSHA256 = "6195af2e7cb1f768602478fd9ace995214faf51fb0eabe60b0732f6f61908077"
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
		// Another kind of code, any white space before code. A bare code is a word of its own.
		{"postal code: 75001", "postal code: 75001"},
		{"Postal code: 75001", "Postal code: 75001"},
		{"postal  code: 75001", "postal  code: 75001"},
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
	for _, unit := range []string{"verification code ", "2fa code 123456789 ", "code: 1 ", "1234 is your ", "Bearer abcdefghij ",
		"認証コード", "κωδικός σας είναι ", "कोडों\u200c ", "postal \u200c code is ", "٤٨٢٩ ١-"} {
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

// codeLabels hold the fixture's labels, less the languages whose native read is pending, as mask.js's CODE_LABELS and
// page-codes.ts's do; its joined languages are credentialJoined's.
func TestTheCodeLabelsAreTheSharedOnes(t *testing.T) {
	raw, err := os.ReadFile(oneTimeCodesPath)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Pending []string                       `json:"native_read_pending"`
		Joined  []string                       `json:"joined"`
		Labels  map[string]map[string][]string `json:"labels"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Labels) == 0 {
		t.Fatalf("the labels: %v", err)
	}
	pending := map[string]bool{}
	for _, l := range v.Pending {
		pending[l] = true
	}
	for lang, kinds := range v.Labels {
		lists, ok := codeLabels[lang]
		if pending[lang] {
			if ok {
				t.Errorf("%s waits for its native read, and codeLabels holds it", lang)
			}
			continue
		}
		if !ok {
			t.Errorf("codeLabels leaves out %s", lang)
			continue
		}
		for kind, words := range kinds {
			got := lists.CaseSensitive
			if kind != "case_sensitive" {
				got = lists.kind(kind)
			}
			if strings.Join(got, "|") != strings.Join(words, "|") {
				t.Errorf("%s %s: codeLabels %q, the fixture %q", lang, kind, got, words)
			}
		}
		for _, kind := range []string{"named", "your", "your_after", "word", "is", "other"} {
			if _, ok := kinds[kind]; !ok && len(lists.kind(kind)) > 0 {
				t.Errorf("%s %s: codeLabels holds words the fixture doesn't", lang, kind)
			}
		}
	}
	for lang := range codeLabels {
		if _, ok := v.Labels[lang]; !ok {
			t.Errorf("codeLabels holds %s, which the fixture doesn't", lang)
		}
	}
	for _, lang := range v.Joined {
		if !credentialJoined[lang] {
			t.Errorf("the fixture's joined %s isn't in credentialJoined", lang)
		}
	}
	if len(v.Joined) != len(credentialJoined) {
		t.Errorf("joined: the fixture %v, credentialJoined %v", v.Joined, credentialJoined)
	}
	// codeOtherBefore steps back over all white space and marks before it looks for a word: none ends with one.
	for lang, lists := range codeLabels {
		for _, w := range lists.Other {
			if r, _ := utf8.DecodeLastRuneInString(w); jsSpace(r) || codeMark(r) {
				t.Errorf("%s's other word %q ends with white space or a mark", lang, w)
			}
		}
	}
}

// Cases the fixture's rules hold beyond its own: each is mask.js maskCodes' answer at kiff/tafs#2828.
func TestCodeLabelsReadAsChrome(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		// A Turkish i is İ too, in capitals.
		{"GİRİŞ KODU 482913", "GİRİŞ KODU [masked]"},
		{"GÜVENLİK KODU 482913", "GÜVENLİK KODU [masked]"},
		// A mark or a ZWNJ before a label isn't a letter; a letter before them is.
		{" ‌code: 482913", " ‌code: [masked]"},
		{"x‌code: 482913", "x‌code: 482913"},
		// A label's own marks are taken, so a letter after them makes another word.
		{"कोडों: 482913", "कोडों: [masked]"},
		{"कोडिंग: 482913", "कोडिंग: 482913"},
		// ſ and the Kelvin sign fold into s and k in a label.
		{"Paſscode 7731", "Paſscode [masked]"},
		{"Verification Kode 7731", "Verification Kode 7731"},
		// TAN as written; Tan isn't one.
		{"TAN: 482913", "TAN: [masked]"},
		{"Tan: 482913", "Tan: 482913"},
		// A label has no letter after it: "codex" and "codes" aren't "code".
		{"codex 482913", "codex 482913"},
		{"Your codes 482913", "Your codes 482913"},
		{"verification codex 482913", "verification codex 482913"},
		{"verification codes 482913", "verification codes 482913"},
		// A digit, or a digit and a dash, just before a code: it's part of a longer number.
		{"Code: 12-482913", "Code: 12-482913"},
		{"code 7-4829", "code 7-4829"},
		{"verification code 12-482913", "verification code 12-482913"},
		{"verification code 7-4829", "verification code 7-4829"},
		{"12-482913 is your code", "12-482913 is your code"},
		{"7-4829 is your login code", "7-4829 is your login code"},
		// A dash with no digit before it is only a dash.
		{"verification code -482913", "verification code -[masked]"},
		{"-482913 is your code", "-[masked] is your code"},
		// A dash-joined group belongs to a longer number, before or after.
		{"verification code 090-1234-5678", "verification code 090-1234-5678"},
		{"verification code 1234-5678", "verification code [masked]"},
		// Digits of any script, in one run or two.
		{"code: ４８٢٩13", "code: [masked]"},
		// A joined label has no boundary.
		{"请输入验证码482913", "请输入验证码[masked]"},
	} {
		if got := maskCodes(c.text); got != c.want {
			t.Errorf("maskCodes(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

// codeDigitsAt's own rule for what stands before a code: no digit, nor a digit and a dash. maskCodes reaches it only
// after a label or a joiner, and none ends in a digit today, so it's pinned here, for a label or path added later.
func TestCodeDigitsHaveNoNumberBefore(t *testing.T) {
	for _, c := range []struct {
		text string
		at   int
		want int
	}{
		{"482913", 0, 6},
		{"-482913", 1, 7},
		{"a-482913", 2, 8},
		{"12-482913", 3, -1},
		{"7-4829", 2, -1},
		{"1482913", 1, -1},
		{"٣-482913", len("٣-"), -1},
	} {
		if got := codeDigitsAt(c.text, c.at); got != c.want {
			t.Errorf("codeDigitsAt(%q, %d) = %d, want %d", c.text, c.at, got, c.want)
		}
	}
}
