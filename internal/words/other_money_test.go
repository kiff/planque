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

// Who may not approve a change through somebody else's sign-in reads so in every language, with what to do instead.
func TestEveryLanguageSaysASignInIsSomebodyElses(t *testing.T) {
	for _, lang := range Languages {
		if s := notYourSignIn[lang]; s == "" || lang != "en" && s == notYourSignIn["en"] {
			t.Errorf("%s: %q", lang, s)
		}
	}
	if len(notYourSignIn) != len(Languages) || NotYourSignInIn("sv") != notYourSignIn["en"] {
		t.Errorf("%d languages of %d", len(notYourSignIn), len(Languages))
	}
}

// A no to a request is said as one in every language, and never by the word for a connection that was ended.
func TestEveryLanguageSaysANo(t *testing.T) {
	for _, lang := range Languages {
		if s := declined[lang]; s == "" || lang != "en" && s == declined["en"] || s == Approve(lang).Disconnected {
			t.Errorf("%s: %q", lang, s)
		}
	}
	if len(declined) != len(Languages) || DeclinedIn("sv") != declined["en"] {
		t.Errorf("%d languages of %d", len(declined), len(Languages))
	}
}

// Whoever lets a taf change things where every taf before it only looked reads so in every language.
func TestEveryLanguageSaysAConnectionOnlyLookedUntilNow(t *testing.T) {
	for _, lang := range Languages {
		if s := firstChange[lang]; s == "" || lang != "en" && s == firstChange["en"] {
			t.Errorf("%s: %q", lang, s)
		}
	}
	if len(firstChange) != len(Languages) || FirstChangeIn("sv") != firstChange["en"] {
		t.Errorf("%d languages of %d", len(firstChange), len(Languages))
	}
}
