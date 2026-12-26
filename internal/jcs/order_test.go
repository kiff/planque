package jcs

import "testing"

// Keys go by their UTF-16 code units, where a character above U+FFFF, two surrogates from U+D800 on, comes before one from
// U+E000 to U+FFFF. UTF-8's bytes have the two the other way round.
func TestKeysGoByTheirUTF16Units(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"a surrogate before U+E000 and up", `{"` + "\ue000" + `":1,"` + "\U0001f600" + `":2}`, `{"` + "\U0001f600" + `":2,"` + "\ue000" + `":1}`},
		{"the same past a shared start", `{"a` + "\uffee" + `":1,"a` + "\U00010000" + `":2}`, `{"a` + "\U00010000" + `":2,"a` + "\uffee" + `":1}`},
		{"one of the two is lower", `{"` + "\U0001f600" + `":1,"` + "\ud7ff" + `":2,"z":3}`, `{"z":3,"` + "\ud7ff" + `":2,"` + "\U0001f600" + `":1}`},
		{"a start goes before what it begins", `{"ab":1,"a":2,"":3}`, `{"":3,"a":2,"ab":1}`},
	} {
		if got, err := Canonical([]byte(c.in)); err != nil || string(got) != c.want {
			t.Errorf("%s: %s %v, want %s", c.name, got, err, c.want)
		}
	}
}

// Each character that has to be escaped is, at a string's start, in its middle, at its end and beside another, and nothing
// else is.
func TestAStringIsEscapedWhereverItsCharacterStands(t *testing.T) {
	for in, want := range map[string]string{
		`"plain é 日本 / <&> ` + "\u2028\x7f" + `"`: `"plain é 日本 / <&> ` + "\u2028\x7f" + `"`,
		`""`:                      `""`,
		`"\"a\"\\b\\"`:            `"\"a\"\\b\\"`,
		`"\u0008\f\n\r\t"`:        `"\b\f\n\r\t"`,
		`"\u0000x\u001f"`:         `"\u0000x\u001f"`,
		`"a\nb\u0001c"`:           `"a\nb\u0001c"`,
		`"\u0061\/\u00e9"`:        `"a/é"`,
		`{"k\n":["\t",{"\"":0}]}`: `{"k\n":["\t",{"\"":0}]}`,
	} {
		if got, err := Canonical([]byte(in)); err != nil || string(got) != want {
			t.Errorf("%s: %s %v, want %s", in, got, err, want)
		}
	}
}
