package words

import (
	"strings"
	"testing"
)

// Every language says why a yes on somebody else's unfinished sign-in is refused, in its own words, and that nothing was
// approved, as its refusal of somebody else's live sign-in says it.
func TestASignInByAnotherIsSaidInEveryLanguage(t *testing.T) {
	if len(signInByAnother) != len(Languages) {
		t.Fatalf("%d languages say it, of %d", len(signInByAnother), len(Languages))
	}
	for _, lang := range Languages {
		got, ok := signInByAnother[lang]
		if !ok || strings.TrimSpace(got) == "" {
			t.Fatalf("%s: not said", lang)
		}
		if lang != "en" && got == signInByAnother["en"] {
			t.Errorf("%s: left in English", lang)
		}
		if SignInByAnotherIn(lang) != got {
			t.Errorf("%s: not the one asked for", lang)
		}
	}
	if !strings.HasSuffix(signInByAnother["en"], "Nothing was approved.") || !strings.HasSuffix(signInByAnother["fr"], "Rien n'a été approuvé.") {
		t.Errorf("nothing approved, unsaid: %q", signInByAnother["en"])
	}
	if SignInByAnotherIn("xx") != signInByAnother["en"] {
		t.Errorf("an unknown language isn't answered in English")
	}
}
