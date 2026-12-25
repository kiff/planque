package words

import (
	"slices"
	"strings"
	"testing"
)

// Whether money is real is said in every language planque speaks, each of the three by its own words.
func TestEveryLanguageSaysWhetherMoneyIsReal(t *testing.T) {
	en := moneyModes["en"]
	for _, lang := range Languages {
		m, ok := moneyModes[lang]
		three := []string{m.Real, m.Test, m.Unknown}
		if !ok || slices.Contains(three, "") || m.Real == m.Test || m.Test == m.Unknown || m.Unknown == m.Real {
			t.Fatalf("%s: %q", lang, three)
		}
		if lang != "en" && (m.Real == en.Real || m.Test == en.Test || m.Unknown == en.Unknown) {
			t.Errorf("%s: left in English: %q", lang, three)
		}
		if strings.Contains(strings.Join(three, ""), "\n") {
			t.Errorf("%s: more than a line", lang)
		}
	}
	if len(moneyModes) != len(Languages) || MoneyModeIn("sv") != en {
		t.Errorf("%d languages of %d", len(moneyModes), len(Languages))
	}
}
