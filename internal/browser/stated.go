package browser

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// statedLang is one language's words for password, and its words that say "is" between one and its value, in the
// order kiff/tafs vectors/text-secret-mask.json lists them (password_words, password_is); a test holds the two the same.
type statedLang struct {
	Lang  string
	Words []string
	Is    []string
}

// statedLangs are the languages the tafs apps ship in, in the vector's order: the order decides which word and which
// is word is tried first.
var statedLangs = []statedLang{
	{"en", []string{"password", "passphrase", "passcode"}, []string{"is", "was", "will be"}},
	{"ar", []string{"كلمة المرور", "كلمة السر"}, []string{"هي", "هو", "ستكون"}},
	{"az", []string{"şifrə", "sifre", "parol", "şifrəniz", "parolunuz"}, nil},
	{"bg", []string{"парола"}, []string{"е", "гласи"}},
	{"bn", []string{"পাসওয়ার্ড"}, []string{"হল", "হলো"}},
	{"ca", []string{"contrasenya"}, []string{"és", "es", "serà"}},
	{"cs", []string{"heslo"}, []string{"je", "zní", "zni"}},
	{"de", []string{"passwort", "kennwort"}, []string{"ist", "lautet"}},
	{"es", []string{"contraseña", "contrasena"}, []string{"es", "será"}},
	{"et", []string{"parool", "salasõna", "salasona"}, []string{"on"}},
	{"fr", []string{"mot de passe"}, []string{"est", "sera"}},
	{"he", []string{"סיסמה", "סיסמא"}, []string{"היא", "הוא", "הינה"}},
	{"hi", []string{"पासवर्ड"}, nil},
	{"hr", []string{"lozinka"}, []string{"je", "glasi"}},
	{"hu", []string{"jelszó", "jelszo", "jelszava", "jelszavad", "jelszavát"}, nil},
	{"hy", []string{"գաղտնաբառ", "գաղտնաբառը", "գաղտնաբառն"}, []string{"է"}},
	{"id", []string{"kata sandi"}, []string{"adalah", "ialah"}},
	{"it", []string{"password"}, []string{"è", "e", "sarà"}},
	{"ja", []string{"パスワード"}, []string{"は", "が"}},
	{"ka", []string{"პაროლი", "პაროლია"}, []string{"არის"}},
	{"km", []string{"ពាក្យសម្ងាត់"}, []string{"គឺ"}},
	{"ko", []string{"비밀번호", "암호"}, []string{"는", "은", "가", "이"}},
	{"lo", []string{"ລະຫັດຜ່ານ"}, []string{"ແມ່ນ", "ຄື"}},
	{"lt", []string{"slaptažodis", "slaptazodis", "slaptažodį"}, []string{"yra"}},
	{"lv", []string{"parole"}, []string{"ir"}},
	{"mk", []string{"лозинка"}, []string{"е", "гласи"}},
	{"mn", []string{"нууц үг"}, []string{"бол"}},
	{"ne", []string{"पासवर्ड"}, nil},
	{"nl", []string{"wachtwoord"}, []string{"is", "luidt"}},
	{"pl", []string{"hasło", "haslo"}, []string{"to", "jest", "brzmi"}},
	{"pt", []string{"senha", "palavra-passe"}, []string{"é", "e", "será"}},
	{"pt-BR", []string{"senha"}, []string{"é", "e", "será"}},
	{"ro", []string{"parolă", "parola"}, []string{"este", "e", "va fi"}},
	{"sk", []string{"heslo"}, []string{"je", "znie"}},
	{"sl", []string{"geslo"}, []string{"je", "se glasi", "glasi"}},
	{"sq", []string{"fjalëkalim", "fjalekalim"}, []string{"është", "eshte", "do të jetë", "do te jete"}},
	{"sr-Latn", []string{"lozinka"}, []string{"je", "glasi"}},
	{"th", []string{"รหัสผ่าน"}, []string{"คือ"}},
	{"tk", []string{"parol", "parolyňyz"}, nil},
	{"tr", []string{"şifre", "sifre", "parola", "şifreniz", "şifren", "parolanız"}, nil},
	{"ur", []string{"پاس ورڈ"}, nil},
	{"vi", []string{"mật khẩu", "mat khau"}, []string{"là", "la"}},
	{"zh-Hans", []string{"密码"}, []string{"是", "为"}},
	{"zh-Hant", []string{"密碼"}, []string{"是", "為"}},
}

// statedWord is a password word, folded, with the is words of every language that lists it (folded, each once, in the
// languages' order), and whether one of those languages is joined (credentialJoined).
type statedWord struct {
	word   string
	joined bool
	is     [][]rune
}

// statedWords are statedLangs' words, folded, each once, in the order first listed.
var statedWords = func() []statedWord {
	var out []statedWord
	seen := map[string]bool{}
	for _, l := range statedLangs {
		for _, w := range l.Words {
			f := foldWord(w)
			if seen[f] {
				continue
			}
			seen[f] = true
			sw := statedWord{word: f}
			isSeen := map[string]bool{}
			for _, other := range statedLangs {
				lists := false
				for _, x := range other.Words {
					lists = lists || foldWord(x) == f
				}
				if !lists {
					continue
				}
				sw.joined = sw.joined || credentialJoined[other.Lang]
				for _, is := range other.Is {
					if fi := foldWord(is); !isSeen[fi] {
						isSeen[fi] = true
						sw.is = append(sw.is, []rune(fi))
					}
				}
			}
			out = append(out, sw)
		}
	}
	return out
}()

// foldWord is a word as the text is read for it: lower case, without format characters (Cf) or marks (M).
func foldWord(w string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.M, r) {
			return -1
		}
		return r
	}, strings.ToLower(w))
}

const (
	// statedPunct join a password word to its value; linePunct may end the word's line; statedColons may follow an
	// is word.
	statedPunct  = ":\uff1a\u17d6\u055d=-\u2013\u2014"
	linePunct    = ":\uff1a\u17d6\u055d-\u2013\u2014"
	statedColons = ":\uff1a\u17d6\u055d"
	// statedQuotes may open a value, or close one alone on its line; statedTrail are left off a value's end.
	statedQuotes = "\"'`\u201c\u201d\u2018\u2019\u00ab\u00bb\u201e\u300c\u300d"
	statedTrail  = ".,;:!?)]}"
)

// statedValueRune is a character a stated password is made of: ASCII from ! to ~ but " ' ` < and >.
func statedValueRune(r rune) bool {
	return r >= '!' && r <= '~' && r != '"' && r != '\'' && r != '`' && r != '<' && r != '>'
}

// loweredRune is r in lower case when that is as long (in UTF-16, as the extension counts), else r: the text is
// lower-cased one character for one. (İ is i, its dot being a mark.)
func loweredRune(r rune) rune {
	if l := unicode.ToLower(r); l != r && utf16.RuneLen(l) == utf16.RuneLen(r) {
		return l
	}
	return r
}

// statedPasswords are the passwords stated in prose in the view v ("Your temporary password is Xy7kq2Lm", "Mot de
// passe : …", "パスワードは … です", or "Password" with the value alone on the next line), as byte offsets [from, to) in
// v, in order. After each password word (not after or before a letter, unless its language is joined), its joiners
// are tried in the vector's order and the first whose value is password-shaped is read: a punctuation joiner, with
// zero to three words of letters before it; an is word, the same way; spaces alone; or the word ending its line and
// the value all of the next line with anything on it. A value is password-shaped when it is 6 or more characters with
// a digit, or 8 or more with a small letter and two capitals after its first, and not an address. The extension's
// mask.js reads the same (statedPasswords).
func statedPasswords(v string) [][2]int {
	vr := []rune(v)
	n := len(vr)
	lv := make([]rune, n)
	for i, r := range vr {
		lv[i] = loweredRune(r)
	}
	lvs := string(lv)
	// runeAt maps a byte offset in lvs to its rune's index.
	var runeAt []int32
	isSpace := func(r rune) bool { return r == ' ' || r == '\t' }
	spaces := func(i int) int {
		for i < n && isSpace(lv[i]) {
			i++
		}
		return i
	}
	letterAt := func(i int) bool { return i < n && unicode.IsLetter(lv[i]) }
	extraWords := func(p, k int) int {
		i := p
		for w := 0; w < k; w++ {
			j := spaces(i)
			if j == i || !letterAt(j) {
				return -1
			}
			i = j
			for letterAt(i) {
				i++
			}
		}
		return i
	}
	hasPrefix := func(q int, w []rune) bool {
		if q+len(w) > n {
			return false
		}
		for k, r := range w {
			if lv[q+k] != r {
				return false
			}
		}
		return true
	}
	// Counts of digits, capitals and small letters before each place, and where each value run ends: made once, the
	// first time a value is read.
	var digits, uppers, lowers, runEnd []int32
	counts := func() {
		digits, uppers, lowers, runEnd = make([]int32, n+1), make([]int32, n+1), make([]int32, n+1), make([]int32, n+1)
		for i, r := range vr {
			digits[i+1], uppers[i+1], lowers[i+1] = digits[i], uppers[i], lowers[i]
			switch {
			case r >= '0' && r <= '9':
				digits[i+1]++
			case r >= 'A' && r <= 'Z':
				uppers[i+1]++
			case r >= 'a' && r <= 'z':
				lowers[i+1]++
			}
		}
		runEnd[n] = int32(n)
		for i := n - 1; i >= 0; i-- {
			if statedValueRune(vr[i]) {
				runEnd[i] = runEnd[i+1]
			} else {
				runEnd[i] = int32(i)
			}
		}
	}
	quote := func(i int) bool { return i < n && strings.ContainsRune(statedQuotes, vr[i]) }
	value := func(q int, line bool) (int, int, bool) {
		if quote(q) {
			q++
		}
		if q >= n || !statedValueRune(vr[q]) {
			return 0, 0, false
		}
		if runEnd == nil {
			counts()
		}
		end := int(runEnd[q])
		to := end
		for to > q && strings.ContainsRune(statedTrail, vr[to-1]) {
			to--
		}
		a, b := q, to
		shaped := b-a >= 6 && digits[b] > digits[a] || b-a >= 8 && lowers[b] > lowers[a] && uppers[b]-uppers[a+1] >= 2
		if !shaped || hasPrefix(q, []rune("//")) || hasPrefix(q, []rune("http://")) || hasPrefix(q, []rune("https://")) {
			return 0, 0, false
		}
		if line {
			k := end
			if quote(k) {
				k++
			}
			for k < n && isSpace(vr[k]) {
				k++
			}
			if k < n && vr[k] != '\n' {
				return 0, 0, false
			}
		}
		return a, b, true
	}
	punct := func(q int) (int, int, bool) {
		if q < n && strings.ContainsRune(statedPunct, lv[q]) {
			return value(spaces(q+1), false)
		}
		return 0, 0, false
	}
	isWord := func(q int, is [][]rune, joined bool) (int, int, bool) {
		for _, w := range is {
			if !hasPrefix(q, w) {
				continue
			}
			r := q + len(w)
			if !joined && !(r < n && (isSpace(lv[r]) || strings.ContainsRune(statedColons, lv[r]))) {
				continue
			}
			r = spaces(r)
			if r < n && strings.ContainsRune(statedColons, lv[r]) {
				r = spaces(r + 1)
			}
			return value(r, false)
		}
		return 0, 0, false
	}
	var found [][2]int
	for _, sw := range statedWords {
		word := []rune(sw.word)
		for from := 0; ; {
			off := strings.Index(lvs[from:], sw.word)
			if off < 0 {
				break
			}
			if runeAt == nil {
				runeAt = make([]int32, len(lvs)+1)
				i := 0
				for b := range lvs {
					runeAt[b] = int32(i)
					i++
				}
				runeAt[len(lvs)] = int32(n)
			}
			at := int(runeAt[from+off])
			_, size := utf8.DecodeRuneInString(lvs[from+off:])
			from += off + size
			p := at + len(word)
			if !sw.joined && (at > 0 && unicode.IsLetter(lv[at-1]) || letterAt(p)) {
				continue
			}
			s0 := spaces(p)
			a, b, got := 0, 0, false
			for k := 0; k < 4 && !got; k++ {
				if e := extraWords(p, k); e >= 0 {
					a, b, got = punct(spaces(e))
				}
			}
			for k := 0; k < 4 && !got && len(sw.is) > 0; k++ {
				e := extraWords(p, k)
				if e < 0 {
					continue
				}
				if q := spaces(e); q > e || k == 0 && sw.joined {
					a, b, got = isWord(q, sw.is, sw.joined)
				}
			}
			if !got && (sw.joined || s0 > p) {
				a, b, got = value(s0, false)
			}
			if !got {
				q := s0
				if q < n && strings.ContainsRune(linePunct, lv[q]) {
					q = spaces(q + 1)
				}
				if q < n && lv[q] == '\n' {
					r := spaces(q + 1)
					for r < n && lv[r] == '\n' {
						r = spaces(r + 1)
					}
					a, b, got = value(r, true)
				}
			}
			if got {
				found = append(found, [2]int{a, b})
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	sort.Slice(found, func(i, j int) bool {
		return found[i][0] < found[j][0] || found[i][0] == found[j][0] && found[i][1] < found[j][1]
	})
	// Rune indices to byte offsets in v.
	byteAt := make([]int, n+1)
	i := 0
	for b := range v {
		byteAt[i] = b
		i++
	}
	byteAt[n] = len(v)
	for k := range found {
		found[k] = [2]int{byteAt[found[k][0]], byteAt[found[k][1]]}
	}
	return found
}
