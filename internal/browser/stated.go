package browser

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// statedLang is one language's words for password, its words that say "is" between one and its value, its words for
// a PIN, and the is words it adds after a PIN word, in the order kiff/tafs vectors/text-secret-mask.json lists them
// (password_words, password_is, pin_words, pin_is); a test holds the two the same.
type statedLang struct {
	Lang     string
	Words    []string
	Is       []string
	PinWords []string
	PinIs    []string
}

// statedLangs are the languages the tafs apps ship in, in the vector's order: the order decides which word and which
// is word is tried first.
var statedLangs = []statedLang{
	{"en", []string{"password", "passphrase", "passcode"}, []string{"is", "was", "will be", "has been reset to", "was reset to", "has been changed to", "was changed to", "has been set to", "was set to", "has been updated to", "is now", "is now set to", "is set to", "is reset to", "is changed to", "is updated to", "set to", "reset to", "changed to", "updated to"}, []string{"PIN", "PIN code"}, []string{"is", "was"}},
	{"ar", []string{"كلمة المرور", "كلمة السر"}, []string{"هي", "هو", "ستكون", "تمت إعادة تعيينها إلى", "تم تغييرها إلى", "أصبحت", "هي الآن", "الآن هي", "إعادة تعيينها إلى", "تغييرها إلى", "تعيينها إلى"}, []string{"رمز PIN", "الرقم السري"}, []string{"هو", "هي"}},
	{"az", []string{"şifrə", "sifre", "parol", "şifrəniz", "parolunuz"}, []string{"artıq"}, []string{"PIN", "PIN kod", "PIN kodunuz"}, nil},
	{"bg", []string{"парола"}, []string{"е", "гласи", "е нулирана на", "е сменена на", "е променена на", "вече е", "сега е", "нулирана на", "сменена на", "променена на", "зададена на"}, []string{"ПИН", "PIN", "ПИН код"}, []string{"е"}},
	{"bn", []string{"পাসওয়ার্ড"}, []string{"হল", "হলো", "এখন", "রিসেট করে", "পরিবর্তন করে"}, []string{"PIN", "পিন", "পিন কোড"}, []string{"হল", "হলো"}},
	{"ca", []string{"contrasenya"}, []string{"és", "es", "serà", "s'ha restablert a", "s'ha canviat a", "ara és", "és ara", "restablerta a", "canviada a", "definida com"}, []string{"PIN", "codi PIN"}, []string{"és"}},
	{"cs", []string{"heslo"}, []string{"je", "zní", "zni", "bylo obnoveno na", "bylo resetováno na", "bylo změněno na", "je nyní", "je teď", "nyní zní", "obnoveno na", "resetováno na", "změněno na", "nastaveno na"}, []string{"PIN", "PIN kód"}, []string{"je", "zní"}},
	{"de", []string{"passwort", "kennwort"}, []string{"ist", "lautet", "wurde auf", "wurde zurückgesetzt auf", "wurde geändert in", "wurde geändert auf", "lautet jetzt", "lautet nun", "ist jetzt", "ist nun", "zurückgesetzt auf", "geändert in", "geändert auf", "gesetzt auf", "festgelegt auf"}, []string{"PIN", "PIN-Code", "Geheimzahl"}, []string{"ist", "lautet"}},
	{"el", []string{"κωδικός πρόσβασης", "κωδικός πρόσβασής", "κωδικό πρόσβασης", "κωδικό πρόσβασής", "κωδικού πρόσβασης", "κωδικού πρόσβασής", "κωδικοί πρόσβασης", "κωδικοί πρόσβασής", "κωδικος προσβασης", "κωδικο προσβασης", "κωδικου προσβασης", "κωδικοι προσβασης", "συνθηματικό", "συνθηματικο", "συνθηματικού", "συνθηματικου"}, []string{"είναι", "θα είναι", "είναι πλέον", "είναι τώρα", "άλλαξε σε", "έχει αλλάξει σε", "επαναφέρθηκε σε", "έχει επαναφερθεί σε", "ορίστηκε σε", "έχει οριστεί σε", "ορίστηκε ως", "έχει οριστεί ως", "ειναι", "θα ειναι", "ειναι πλεον", "ειναι τωρα", "αλλαξε σε", "εχει αλλαξει σε", "επαναφερθηκε σε", "εχει επαναφερθει σε", "οριστηκε σε", "εχει οριστει σε", "οριστηκε ως", "εχει οριστει ως"}, []string{"PIN", "κωδικός PIN", "κωδικό PIN", "κωδικος PIN", "κωδικο PIN"}, []string{"είναι", "ειναι"}},
	{"es", []string{"contraseña", "contrasena"}, []string{"es", "será", "se ha restablecido a", "ha sido restablecida a", "se cambió a", "ha cambiado a", "ahora es", "es ahora", "restablecida a", "restablecido a", "cambiada a", "cambiado a", "establecida en", "establecido en"}, []string{"PIN", "código PIN", "NIP"}, []string{"es"}},
	{"et", []string{"parool", "salasõna", "salasona"}, []string{"on", "on nüüd", "on nüüdsest"}, []string{"PIN", "PIN-kood"}, []string{"on"}},
	{"fr", []string{"mot de passe"}, []string{"est", "sera", "a été réinitialisé à", "a été changé en", "a été modifié en", "est désormais", "est maintenant", "est à présent", "réinitialisé à", "changé en", "modifié en", "défini sur", "défini à"}, []string{"PIN", "code PIN", "code confidentiel"}, []string{"est"}},
	{"he", []string{"סיסמה", "סיסמא"}, []string{"היא", "הוא", "הינה", "אופסה ל-", "אופסה ל", "שונתה ל-", "שונתה ל", "היא עכשיו", "עכשיו היא", "כעת היא", "הוגדרה ל-", "הוגדרה ל"}, []string{"קוד PIN"}, []string{"הוא", "היא"}},
	{"hi", []string{"पासवर्ड"}, []string{"अब", "बदलकर", "रीसेट करके"}, []string{"PIN", "पिन", "पिन कोड"}, nil},
	{"hr", []string{"lozinka"}, []string{"je", "glasi", "je resetirana na", "je promijenjena u", "je sada", "sada glasi", "resetirana na", "promijenjena u", "postavljena na"}, []string{"PIN"}, []string{"je", "glasi"}},
	{"hu", []string{"jelszó", "jelszo", "jelszava", "jelszavad", "jelszavát"}, []string{"mostantól", "ezentúl"}, []string{"PIN", "PIN-kód", "PIN-kódja", "PIN-kódod"}, nil},
	{"hy", []string{"գաղտնաբառ", "գաղտնաբառը", "գաղտնաբառն"}, []string{"է", "այժմ", "այժմ է"}, []string{"PIN", "PIN կոդ", "PIN կոդը"}, []string{"է"}},
	{"id", []string{"kata sandi"}, []string{"adalah", "ialah", "telah diatur ulang menjadi", "telah direset menjadi", "telah diubah menjadi", "diubah menjadi", "sekarang adalah", "sekarang", "menjadi", "diatur ulang menjadi", "direset menjadi", "diatur menjadi", "disetel ke"}, []string{"PIN", "kode PIN"}, []string{"adalah"}},
	{"it", []string{"password"}, []string{"è", "e", "sarà", "è stata reimpostata su", "è stata reimpostata a", "è stata cambiata in", "è stata modificata in", "ora è", "è ora", "adesso è", "reimpostata su", "reimpostata a", "cambiata in", "modificata in", "impostata su", "impostata a"}, []string{"PIN", "codice PIN"}, []string{"è"}},
	{"ja", []string{"パスワード"}, []string{"は", "が"}, []string{"PINコード", "暗証番号"}, []string{"は", "が"}},
	{"ka", []string{"პაროლი", "პაროლია"}, []string{"არის", "ახლა", "ახლა არის"}, []string{"PIN", "PIN კოდი", "პინ კოდი"}, []string{"არის"}},
	{"km", []string{"ពាក្យសម្ងាត់"}, []string{"គឺ", "ត្រូវបានកំណត់ឡើងវិញទៅ", "ត្រូវបានប្តូរទៅ", "ឥឡូវនេះគឺ", "កំណត់ឡើងវិញទៅ", "ប្តូរទៅ", "កំណត់ទៅ"}, []string{"លេខកូដ PIN"}, []string{"គឺ"}},
	{"ko", []string{"비밀번호", "암호"}, []string{"는", "은", "가", "이", "는 이제", "은 이제", "가 이제"}, []string{"PIN 번호", "핀 번호"}, []string{"는", "은", "가", "이"}},
	{"lo", []string{"ລະຫັດຜ່ານ"}, []string{"ແມ່ນ", "ຄື", "ຖືກຣີເຊັດເປັນ", "ຖືກປ່ຽນເປັນ", "ຕອນນີ້ແມ່ນ", "ຣີເຊັດເປັນ", "ປ່ຽນເປັນ", "ຕັ້ງເປັນ"}, []string{"ລະຫັດ PIN"}, []string{"ແມ່ນ", "ຄື"}},
	{"lt", []string{"slaptažodis", "slaptazodis", "slaptažodį"}, []string{"yra", "buvo pakeistas į", "pakeistas į", "atkurtas į", "dabar yra"}, []string{"PIN", "PIN kodas"}, []string{"yra"}},
	{"lv", []string{"parole"}, []string{"ir", "ir atiestatīta uz", "ir nomainīta uz", "tagad ir", "atiestatīta uz", "nomainīta uz", "iestatīta uz"}, []string{"PIN", "PIN kods"}, []string{"ir"}},
	{"mk", []string{"лозинка"}, []string{"е", "гласи", "е ресетирана на", "е променета во", "сега е", "сега гласи", "ресетирана на", "променета во", "поставена на"}, []string{"PIN", "ПИН"}, []string{"е", "гласи"}},
	{"mn", []string{"нууц үг"}, []string{"бол", "одоо", "одоо бол"}, []string{"PIN", "ПИН", "ПИН код"}, []string{"бол"}},
	{"ne", []string{"पासवर्ड"}, []string{"अब"}, []string{"PIN", "पिन", "पिन कोड"}, nil},
	{"nl", []string{"wachtwoord"}, []string{"is", "luidt", "is gewijzigd in", "is gewijzigd naar", "is gereset naar", "is nu", "luidt nu", "gewijzigd in", "gewijzigd naar", "gereset naar", "ingesteld op"}, []string{"pincode", "PIN"}, []string{"is", "luidt"}},
	{"pl", []string{"hasło", "haslo"}, []string{"to", "jest", "brzmi", "zostało zresetowane na", "zostało zmienione na", "to teraz", "jest teraz", "brzmi teraz", "zresetowane na", "zmienione na", "ustawione na"}, []string{"PIN", "kod PIN"}, []string{"to", "jest", "brzmi"}},
	{"pt", []string{"senha", "palavra-passe"}, []string{"é", "e", "será", "foi redefinida para", "foi alterada para", "foi reposta para", "é agora", "agora é", "passa a ser", "redefinida para", "alterada para", "definida para", "reposta para", "mudada para"}, []string{"PIN", "código PIN"}, []string{"é"}},
	{"pt-BR", []string{"senha"}, []string{"é", "e", "será", "foi redefinida para", "foi alterada para", "agora é", "é agora", "passou a ser", "redefinida para", "alterada para", "definida para", "reposta para", "mudada para"}, []string{"PIN", "código PIN"}, []string{"é"}},
	{"ro", []string{"parolă", "parola"}, []string{"este", "e", "va fi", "a fost resetată la", "a fost schimbată în", "a fost modificată în", "este acum", "e acum", "acum este", "resetată la", "schimbată în", "modificată în", "setată la"}, []string{"PIN", "cod PIN", "codul PIN"}, []string{"este", "e"}},
	{"sk", []string{"heslo"}, []string{"je", "znie", "bolo obnovené na", "bolo resetované na", "bolo zmenené na", "je teraz", "teraz znie", "obnovené na", "resetované na", "zmenené na", "nastavené na"}, []string{"PIN", "PIN kód"}, []string{"je", "znie"}},
	{"sl", []string{"geslo"}, []string{"je", "se glasi", "glasi", "je bilo ponastavljeno na", "je bilo spremenjeno v", "je zdaj", "se zdaj glasi", "ponastavljeno na", "spremenjeno v", "nastavljeno na"}, []string{"PIN", "koda PIN"}, []string{"je", "se glasi"}},
	{"sq", []string{"fjalëkalim", "fjalekalim"}, []string{"është", "eshte", "do të jetë", "do te jete", "u rivendos në", "u ndryshua në", "tani është", "është tani", "rivendos në", "ndryshua në", "caktua në"}, []string{"PIN", "kodi PIN"}, []string{"është"}},
	{"sr-Latn", []string{"lozinka"}, []string{"je", "glasi", "je resetovana na", "je promenjena u", "je sada", "sada glasi", "resetovana na", "promenjena u", "postavljena na"}, []string{"PIN"}, []string{"je", "glasi"}},
	{"th", []string{"รหัสผ่าน"}, []string{"คือ", "ถูกรีเซ็ตเป็น", "ถูกเปลี่ยนเป็น", "เปลี่ยนเป็น", "ตอนนี้คือ", "ใหม่คือ", "รีเซ็ตเป็น", "ตั้งเป็น"}, []string{"รหัส PIN"}, []string{"คือ"}},
	{"tk", []string{"parol", "parolyňyz"}, []string{"indi"}, []string{"PIN", "PIN kody"}, nil},
	{"tr", []string{"şifre", "sifre", "parola", "şifreniz", "şifren", "parolanız"}, []string{"artık"}, []string{"PIN", "PIN kodu", "PIN kodunuz"}, nil},
	{"ur", []string{"پاس ورڈ"}, []string{"اب"}, []string{"پن کوڈ"}, nil},
	{"vi", []string{"mật khẩu", "mat khau"}, []string{"là", "la", "đã được đặt lại thành", "đã được đổi thành", "đã được thay đổi thành", "bây giờ là", "hiện là", "giờ là", "đặt lại thành", "đổi thành", "thay đổi thành", "đặt thành"}, []string{"mã PIN", "PIN"}, []string{"là"}},
	{"zh-Hans", []string{"密码"}, []string{"是", "为", "已重置为", "已更改为", "已改为", "重置为", "现在是", "更改为", "改为", "设为", "设置为"}, []string{"PIN码"}, []string{"是", "为"}},
	{"zh-Hant", []string{"密碼"}, []string{"是", "為", "已重設為", "已變更為", "已改為", "現在是", "重設為", "變更為", "改為", "設為", "設定為"}, []string{"PIN碼"}, []string{"是", "為"}},
}

// statedWord is a password or PIN word, folded, with the is words of every language that lists it (folded, each once,
// the languages' order kept among words of one length, then longest first so "is now" is tried before "is"; a PIN
// word's language adds its PIN is words after its password ones), whether one of those languages is joined
// (credentialJoined), and whether it's a PIN word.
type statedWord struct {
	word   string
	joined bool
	pin    bool
	is     [][]rune
}

// statedWords are statedLangs' password words, then their PIN words, folded, each once in its kind, in the order first
// listed.
var statedWords = append(statedEntries(false), statedEntries(true)...)

func statedEntries(pin bool) []statedWord {
	wordsOf := func(l statedLang) []string {
		if pin {
			return l.PinWords
		}
		return l.Words
	}
	var out []statedWord
	seen := map[string]bool{}
	for _, l := range statedLangs {
		for _, w := range wordsOf(l) {
			f := foldWord(w)
			if seen[f] {
				continue
			}
			seen[f] = true
			sw := statedWord{word: f, pin: pin}
			isSeen := map[string]bool{}
			for _, other := range statedLangs {
				lists := false
				for _, x := range wordsOf(other) {
					lists = lists || foldWord(x) == f
				}
				if !lists {
					continue
				}
				sw.joined = sw.joined || credentialJoined[other.Lang]
				is := other.Is
				if pin {
					is = append(append([]string(nil), other.Is...), other.PinIs...)
				}
				for _, x := range is {
					if fi := foldWord(x); !isSeen[fi] {
						isSeen[fi] = true
						sw.is = append(sw.is, []rune(fi))
					}
				}
			}
			// Longest first, counted as the extension counts (UTF-16), the order kept among equals.
			sort.SliceStable(sw.is, func(i, j int) bool { return utf16Len(sw.is[i]) > utf16Len(sw.is[j]) })
			out = append(out, sw)
		}
	}
	return out
}

// utf16Len is how long rs is in UTF-16.
func utf16Len(rs []rune) int {
	n := 0
	for _, r := range rs {
		n += utf16.RuneLen(r)
	}
	return n
}

// foldWord is a word as the text is read for it: lower case, without format characters (Cf) or marks (M), a final
// sigma as σ.
func foldWord(w string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.M, r) {
			return -1
		}
		return sigma(r)
	}, strings.ToLower(w))
}

// sigma is r, with Greek's final sigma ς as σ: JavaScript lower-cases a word in capitals (ΚΩΔΙΚΟΣ) with ς at its
// end, and one character alone with σ, so both are read as σ, in the words and in the text. ς and σ are as long in
// UTF-8 and UTF-16, so no offset moves.
func sigma(r rune) rune {
	if r == 'ς' {
		return 'σ'
	}
	return r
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
// lower-cased one character for one. (İ is i, its dot being a mark; ς is σ.)
func loweredRune(r rune) rune {
	if l := unicode.ToLower(r); l != r && utf16.RuneLen(l) == utf16.RuneLen(r) {
		return sigma(l)
	}
	return sigma(r)
}

// statedPasswords are the passwords stated in prose in the view v ("Your temporary password is Xy7kq2Lm", "Mot de
// passe : …", "パスワードは … です", "Your password has been reset to …", or "Password" or "is:" with the value alone on
// a later line), and each PIN ("Your PIN is 4821"), as byte offsets [from, to) in v, in order. After each word (not
// after or before a letter, unless its language is joined), its joiners are tried in the vector's order and the first
// whose value is shaped is read: a punctuation joiner, with zero to three words of letters before it; an is word
// (longest first), the same way; each of these with its value on the same line, or alone on a later one when its line
// ends there; spaces alone; or the word ending its line and the value all of the next line with anything on it. A
// password's value is shaped when it is 6 or more characters with a digit, or 8 or more with a small letter and two
// capitals after its first, and not an address; a PIN's when it is 4 to 8 digits. The extension's mask.js reads the
// same (statedPasswords).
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
	// pin is whether the word being read is a PIN word: its value is then 4 to 8 digits.
	pin := false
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
		var shaped bool
		if pin {
			shaped = b-a >= 4 && b-a <= 8 && int(digits[b]-digits[a]) == b-a
		} else {
			shaped = b-a >= 6 && digits[b] > digits[a] || b-a >= 8 && lowers[b] > lowers[a] && uppers[b]-uppers[a+1] >= 2
		}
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
			if k < n && !isLineBreak(vr[k]) {
				return 0, 0, false
			}
		}
		return a, b, true
	}
	// lineValue is, when a line ends at q, the value alone on the next line that isn't blank.
	lineValue := func(q int) (int, int, bool) {
		if !(q < n && isLineBreak(lv[q])) {
			return 0, 0, false
		}
		r := spaces(q + 1)
		for r < n && isLineBreak(lv[r]) {
			r = spaces(r + 1)
		}
		return value(r, true)
	}
	// valueOrLine is the value at q, or on the next line when q's line ends there.
	valueOrLine := func(q int) (int, int, bool) {
		if a, b, ok := value(q, false); ok {
			return a, b, true
		}
		return lineValue(q)
	}
	punct := func(q int) (int, int, bool) {
		if q < n && strings.ContainsRune(statedPunct, lv[q]) {
			return valueOrLine(spaces(q + 1))
		}
		return 0, 0, false
	}
	isWord := func(q int, is [][]rune, joined bool) (int, int, bool) {
		for _, w := range is {
			if !hasPrefix(q, w) {
				continue
			}
			r := q + len(w)
			if !joined && !(r < n && (isSpace(lv[r]) || isLineBreak(lv[r]) || strings.ContainsRune(statedColons, lv[r]))) {
				continue
			}
			r = spaces(r)
			if r < n && strings.ContainsRune(statedColons, lv[r]) {
				r = spaces(r + 1)
			}
			return valueOrLine(r)
		}
		return 0, 0, false
	}
	var found [][2]int
	for _, sw := range statedWords {
		pin = sw.pin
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
				a, b, got = lineValue(q)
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
