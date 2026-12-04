package browser

import "testing"

// Greek's final sigma reads as σ in the words and in the text, however it's written: JavaScript lower-cases a word in
// capitals with ς at its end, and Go and one character alone with σ.
func TestFinalSigmaReadsAsSigma(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"ΚΩΔΙΚΟΣ ΠΡΟΣΒΑΣΗΣ", "κωδικοσ προσβασησ"},
		{"κωδικος προσβασης", "κωδικοσ προσβασησ"},
		{"Κωδικός πρόσβασής", "κωδικόσ πρόσβασήσ"},
		{"κωδικός", "κωδικοσ"},
	} {
		if got := foldWords(c.in); got != c.want {
			t.Errorf("foldWords(%q) = %q, want %q", c.in, got, c.want)
		}
		if got := foldWord(c.in); got != c.want {
			t.Errorf("foldWord(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	for _, r := range []rune{'Σ', 'σ', 'ς'} {
		if got := loweredRune(r); got != 'σ' {
			t.Errorf("loweredRune(%q) = %q, want σ", r, got)
		}
	}
}
