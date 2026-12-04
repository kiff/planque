package browser

// credentialWords are the words that make a bare key-shaped run in the text near them a secret (MaskSecrets), by
// language: every language the tafs apps ship in, and Simplified Chinese. A word with an accent is listed again without
// it, as a page written with combining accents reads once folded (foldWords). kiff/tafs vectors/text-secret-mask.json
// holds the same lists, and the owner's Chrome reads them from there; a test fails when the two differ.
var credentialWords = map[string][]string{
	"en":      {"key", "apikey", "accesskey", "privatekey", "secretkey", "authkey", "token", "accesstoken", "authtoken", "secret", "password", "passphrase", "passcode", "credential", "bearer"},
	"ar":      {"مفتاح", "رمز مميز", "رمز الوصول", "سر", "كلمة المرور", "كلمة السر"},
	"az":      {"açar", "acar", "token", "gizli", "şifrə", "sifre", "parol", "şifrəniz", "parolunuz"},
	"bg":      {"ключ", "токен", "тайна", "парола"},
	"bn":      {"চাবি", "টোকেন", "গোপন", "পাসওয়ার্ড"},
	"ca":      {"clau", "testimoni", "secret", "contrasenya"},
	"cs":      {"klíč", "klic", "token", "tajný", "tajny", "heslo"},
	"de":      {"schlüssel", "schlussel", "token", "geheimnis", "passwort", "kennwort", "zugangsdaten"},
	"el":      {"κλειδί", "κλειδι", "token", "διακριτικό", "διακριτικο", "μυστικό", "μυστικο", "κωδικός", "κωδικος", "κωδικός πρόσβασης", "κωδικός πρόσβασής", "κωδικό πρόσβασης", "κωδικό πρόσβασής", "κωδικού πρόσβασης", "κωδικού πρόσβασής", "κωδικοί πρόσβασης", "κωδικοί πρόσβασής", "κωδικος προσβασης", "κωδικο προσβασης", "κωδικου προσβασης", "κωδικοι προσβασης", "συνθηματικό", "συνθηματικο", "συνθηματικού", "συνθηματικου"},
	"es":      {"clave", "token", "secreto", "contraseña", "contrasena", "credencial"},
	"et":      {"võti", "voti", "token", "saladus", "parool", "salasõna", "salasona"},
	"fr":      {"clé", "cle", "jeton", "secret", "mot de passe", "identifiants"},
	"he":      {"מפתח", "טוקן", "אסימון", "סוד", "סיסמה", "סיסמא"},
	"hi":      {"कुंजी", "टोकन", "गुप्त", "पासवर्ड"},
	"hr":      {"ključ", "kljuc", "token", "tajna", "lozinka"},
	"hu":      {"kulcs", "token", "titok", "jelszó", "jelszo", "jelszava", "jelszavad", "jelszavát"},
	"hy":      {"բանալի", "տոկեն", "գաղտնի", "գաղտնաբառ", "գաղտնաբառը", "գաղտնաբառն"},
	"id":      {"kunci", "token", "rahasia", "kata sandi"},
	"it":      {"chiave", "token", "segreto", "password", "credenziali"},
	"ja":      {"キー", "鍵", "トークン", "シークレット", "秘密", "パスワード"},
	"ka":      {"გასაღები", "ტოკენი", "საიდუმლო", "პაროლი", "პაროლია"},
	"km":      {"សោ", "ថូខឹន", "សម្ងាត់", "ពាក្យសម្ងាត់"},
	"ko":      {"키", "토큰", "시크릿", "비밀", "비밀번호", "암호"},
	"lo":      {"ກະແຈ", "ໂທເຄັນ", "ຄວາມລັບ", "ລະຫັດຜ່ານ"},
	"lt":      {"raktas", "raktą", "rakta", "žetonas", "zetonas", "paslaptis", "slaptažodis", "slaptazodis", "slaptažodį"},
	"lv":      {"atslēga", "atslega", "marķieris", "markieris", "žetons", "zetons", "noslēpums", "noslepums", "parole"},
	"mk":      {"клуч", "токен", "тајна", "лозинка"},
	"mn":      {"түлхүүр", "токен", "нууц", "нууц үг"},
	"ne":      {"कुञ्जी", "साँचो", "टोकन", "गोप्य", "पासवर्ड"},
	"nl":      {"sleutel", "token", "geheim", "wachtwoord"},
	"pl":      {"klucz", "token", "sekret", "hasło", "haslo"},
	"pt":      {"chave", "token", "segredo", "senha", "palavra-passe", "credencial"},
	"pt-BR":   {"chave", "token", "segredo", "senha", "credencial"},
	"ro":      {"cheie", "cheia", "token", "secret", "parolă", "parola"},
	"sk":      {"kľúč", "kluc", "token", "tajný", "tajny", "heslo"},
	"sl":      {"ključ", "kljuc", "žeton", "zeton", "skrivnost", "geslo"},
	"sq":      {"çelës", "çelësi", "celes", "celesi", "token", "sekret", "fjalëkalim", "fjalekalim"},
	"sr-Latn": {"ključ", "kljuc", "token", "tajna", "lozinka"},
	"th":      {"คีย์", "กุญแจ", "โทเค็น", "ความลับ", "รหัสผ่าน"},
	"tk":      {"açar", "acar", "token", "gizlin", "parol", "açar söz", "parolyňyz"},
	"tr":      {"anahtar", "token", "belirteç", "belirtec", "gizli", "şifre", "sifre", "parola", "şifreniz", "şifren", "parolanız"},
	"ur":      {"کلید", "ٹوکن", "خفیہ", "پاس ورڈ"},
	"vi":      {"khóa", "khoá", "khoa", "mã thông báo", "ma thong bao", "bí mật", "bi mat", "mật khẩu", "mat khau"},
	"zh-Hans": {"密钥", "秘钥", "令牌", "密码", "机密"},
	"zh-Hant": {"金鑰", "密鑰", "權杖", "令牌", "密碼", "機密"},
}

// credentialJoined are the languages written without spaces between words, or that join a word to what comes before
// it (an article, a prefix): their credential words may be anywhere in the text, not only after a non-letter.
var credentialJoined = map[string]bool{"ar": true, "he": true, "ur": true, "ja": true, "ko": true, "zh-Hans": true, "zh-Hant": true, "th": true, "lo": true, "km": true}
