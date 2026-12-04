package browser

import (
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// labelledValueReference is the labelled value as one regular expression, labelledName's name with its : or = and
// then the value (group 2): what labelledSpans reads, a stretch at a time.
var labelledValueReference = regexp.MustCompile(labelledNamePattern() + `\s*[:=]\s*("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s"',;<>]{4,})`)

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
