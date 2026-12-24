package words

import "testing"

// A key for the other kind of money is answered in every language planque speaks, with what stays and who to ask.
func TestEveryLanguageSaysAKeyIsForOtherMoney(t *testing.T) {
	for _, lang := range Languages {
		if s := otherMoney[lang]; s == "" || lang != "en" && s == otherMoney["en"] {
			t.Errorf("%s: %q", lang, s)
		}
	}
	if len(otherMoney) != len(Languages) || OtherMoneyIn("sv") != otherMoney["en"] {
		t.Errorf("%d languages of %d", len(otherMoney), len(Languages))
	}
}
