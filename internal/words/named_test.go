package words

import (
	"strings"
	"testing"
	"unicode"
)

// Invariant: a name from outside planque is a name in the words a person signs, whatever is in it
// Category: truth
// Refused: every sign that isn't a letter, a digit or one of the few a name has, of any script, seen or not
func TestANameIsWrittenAsAName(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.In(r, unicode.Mn, unicode.Mc) || strings.ContainsRune(".,&-'/@+_’׳", r) {
			continue
		}
		if got := Named("Acme" + string(r) + "x"); got != "Acmex" && got != "Acme x" {
			t.Errorf("%U stays in %q", r, got)
		}
	}
	// No name holds a mark any language's text stands it between, nor one that looks like it.
	for _, r := range "\"“”„‟«»「」❝❞❠″〃״ˮʺ()（）❩⦆〕﹚【】:;!?…•\n" {
		if got := Named("Acme" + string(r) + "x"); got != "Acme x" {
			t.Errorf("%U: %q", r, got)
		}
	}
	for given, want := range map[string]string{"Ana’s shop": "Ana's shop", "Acme (Paris)": "Acme Paris", "ana+shop_1@example.com": "ana+shop_1@example.com",
		" 東京  支店 ": "東京 支店", "ビリー": "ビリー", "Łódź & Söhne": "Łódź & Söhne", "दुकान हिन्दी": "दुकान हिन्दी", "ร้านน้ำ": "ร้านน้ำ", "متجر أَنَس": "متجر أَنَس", "Кав’ярня": "Кав'ярня", "a\u200bb": "ab", "": ""} {
		if got := Named(given); got != want {
			t.Errorf("%q is written %q, want %q", given, got, want)
		}
	}
	for _, lang := range Languages {
		if got := Approve(lang).Name("Acme"); len([]rune(got)) < 6 || Named(got) != "Acme" {
			t.Errorf("%s: %q isn't a name between marks", lang, got)
		}
	}
}
