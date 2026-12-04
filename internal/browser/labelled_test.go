package browser

import (
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// labelledValueReference is the labelled value as one regular expression, labelledName's name with its : or = and
// then the value (group 2), a quoted value with what is glued to its closing quote: what labelledSpans reads, a stretch at a time.
var labelledValueReference = regexp.MustCompile(labelledNamePattern() + jsSpaceClass + `*[:=]` + jsSpaceClass + `*("[^"\n]{4,}"` + valueRunClass + `*|'[^'\n]{4,}'` + valueRunClass + `*|` + valueRunClass + `{4,})`)

// valueRunClass is a character an unquoted value, or what is glued to a quoted one's closing quote, is made of.
const valueRunClass = `[^\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}"',;<>]`

func referenceSpans(v string) [][2]int {
	var spans [][2]int
	for _, m := range labelledValueReference.FindAllStringSubmatchIndex(v, -1) {
		spans = append(spans, [2]int{m[4], m[5]})
	}
	return spans
}

func checkLabelledSpans(t *testing.T, v string) {
	t.Helper()
	if got, want := labelledSpans(v), referenceSpans(v); !slices.Equal(got, want) {
		t.Errorf("labelledSpans(%q) = %v, the expression finds %v", v, got, want)
	}
}

// labelledSpans finds what the one expression finds, on the shared vector's texts and labels, on texts made to sit on
// its edges, and on many texts built at random from the pieces names, separators and values are made of.
func TestLabelledSpansAreTheExpressions(t *testing.T) {
	for _, c := range readTextSecretVector(t).Cases {
		for _, s := range []string{c.Text, c.Label} {
			v, _ := secretView(s)
			checkLabelledSpans(t, v)
		}
	}
	for _, v := range []string{
		"", "password", "password=", "password=abc", "password=abcd", "password = abcd", "password\n:\n\nabcd",
		"x password=abcd", "-password=abcd", "_password=abcd", "spassword=abcd", "spin=abcd", "SPIN=abcd", "MaxPin=abcd",
		"dbPwd=abcd", "DBPWD=abcd", "DB_PASS=abcd", "DB__PASS=abcd", "pass=abcd", "_pass=abcd", "a_b_c_pass=abcd",
		"Authentication__Google__ClientSecret=abcd", "myDBPassword: abcd", "JWTSecret=abcd", "IDToken=abcd",
		"secret access key=abcd", "secret-access-key=abcd", "secret  key=abcd", "api key: abcd", "session_id=abcd",
		`password="abc"`, `password="abcd"`, `password="ab` + "\n" + `cd"`, `password='abcd'`, `password="abcd`,
		`password='abcd"`, `password=ab"cd`, "password=abcd;password=efgh", "password=abcd:password=efgh",
		"password=abcd password=efgh", "password=password=abcd", "password:password:abcd", "password==abcd",
		"x:password=abcd", "x=password=abcd", "password=abc password=abcd", "token=abcd\u212a", "\u212aey=abcd",
		"api\u212aey=abcd", "\u017fecret=abcd", "Secret=abcdé", "pässword=abcd", "日本password=abcd", "é password=abcd",
		"password=日本語です", "password=\u00a0abcd", "password=\vabcd", "password\v=abcd", "cookie: a b c d", "pin=1234",
		"Pin=1234", "x Pin=1234", "aPin=1234", "APin=1234", "aPIN=1234", "https://x.example/?password=abcd",
		"password=https://x.example/", "\"password\": \"abcd\"", "'token': 'abcd'", "<pwd>=abcd", "pwd<=abcd",
	} {
		checkLabelledSpans(t, v)
	}
	pieces := []string{
		"password", "Password", "PASSWORD", "pass", "PASS", "_pass", "DB_", "db", "my", "Pwd", "pwd", "PIN", "Pin", "pin",
		"S", "s", "spin", "secret", "Secret", "access", "key", "Key", "Token", "token", "ID", "session", "cookie", "api",
		"\u212a", "\u017f", "_", "__", "-", " ", "  ", "\t", "\n", "\r", "\v", "\u00a0", ":", "=", "\"", "'", ",", ";",
		"<", ">", "abcd", "x", "12345", "é", "日本", "https://", "a/b", "=abcd ", ": \"abcd\"",
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 30_000 {
		var b strings.Builder
		for range 1 + r.IntN(14) {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		checkLabelledSpans(t, b.String())
	}
}

func FuzzLabelledSpans(f *testing.F) {
	for _, s := range []string{"password=abcd", "x DB_PASS: \"abcd\"", "dbPassword=abcd;SPIN=abcd", "a:b=c pwd = abcd"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, v string) { checkLabelledSpans(t, v) })
}

// What a page shows, and what a picture's text is masked to, give the browser extension's answers where a labelled
// value runs into an address that carries a credential, where a quoted value is followed by more text, where white
// space other than ASCII sits around a labelled value, and where a value's characters are outside the BMP.
func TestShownLabelledValues(t *testing.T) {
	for in, want := range map[string]string{
		"api_key: hunter2!https://x.test/a?next=%2Freset%3Ftoken%3DAbC123def456":    "api_key: [masked]",
		"password=\"Xy7kq2Lm\"48219375":                                             "password=[masked]",
		"password=Xy7kq2Lm\u2029next line":                                          "password=[masked]\u2029next line",
		"password=Xy7kq2Lm\u2028next line":                                          "password=[masked]\u2028next line",
		"password:\u00a0Xy7kq2Lm ok":                                                "password:\u00a0[masked] ok",
		"password=\u3000Xy7kq2Lm ok":                                                "password=\u3000[masked] ok",
		"password=\vXy7kq2Lm ok":                                                    "password=\v[masked] ok",
		"pin\u2028=!PIN:":                                                           "pin\u2028=[masked]",
		"secret\u00a0: Xy7kq2Lm":                                                    "secret\u00a0: [masked]",
		"password=\"abcd\u2028efgh\" ok":                                            "password=[masked] ok",
		"password=abcd1234 pin=55667788 see https://x.test/a?token=AbC123def456 ok": "password=[masked] pin=[masked] see https://x.test/a?token=%5Bmasked%5D ok",
		"password=abcd1234 pin=55667788 api_key: hunter2!https://x.test/a?token=AbC123def456 ok": "password=[masked] pin=[masked] api_key: [masked] ok",
		"password=\U0001F600\U0001F600 ok":     "password=[masked] ok",
		"password=\"\U0001F600\U0001F600\" ok": "password=[masked] ok",
		"password=\U0001F600a ok":              "password=\U0001F600a ok",
		"see https://x.test/a?next=b ok":       "see https://x.test/a?next=b ok",
	} {
		if got := MaskSecrets(in, ""); got != want {
			t.Errorf("MaskSecrets(%q) = %q, want %q", in, got, want)
		}
		if got := MaskShown(in, ""); got != want {
			t.Errorf("MaskShown(%q) = %q, want %q", in, got, want)
		}
	}
}
