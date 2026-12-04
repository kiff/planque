package browser

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"math/big"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A picture of a page for the model (browse_look): the viewport, with every
// password field and every cross-site frame covered by an opaque box painted
// onto the image after the capture, never in the page. No picture is taken
// (LookWhy, in tafs' vectors/page-look.json order) of a tab that isn't shown,
// of a sensitive site, when the covers can't be trusted, of a page that takes
// a payment or shows a card field, of a page with a one-time-code field, or
// of a page whose text holds a secret a cover can't catch. The same covers serve any picture of a
// run that leaves the worker.
const (
	// LookUncovered: the covers couldn't be trusted (the page was loading, a
	// secret node couldn't be measured, or the boxes moved during the capture).
	LookUncovered = "look_uncovered"
	// LookPayment: the page takes a payment; it's read by its tree and its
	// checkout read only.
	LookPayment = "look_payment"
	// LookCode: a one-time-code field is on the page.
	LookCode = "look_code"
	// LookSecretText: the page's text holds a full card number, an IBAN, a key
	// or a credential in a link, which pixels can't be masked of.
	LookSecretText = "look_secret_text"
	// LookHidden: the tab isn't shown; it's never brought forward for one.
	LookHidden = "look_hidden"
	// LookSensitive: the page is on a sensitive site (chrome-sensitive.json),
	// whatever the grant allows.
	LookSensitive = "look_sensitive"
)

// LookReason says why is one of the reasons a picture isn't taken.
func LookReason(why string) bool {
	switch why {
	case LookUncovered, LookPayment, LookCode, LookSecretText, LookHidden, LookSensitive:
		return true
	}
	return false
}

// LookFacts are what decides whether a page may be pictured, as both
// browsers read them (tafs' vectors/page-look.json). The zero value is a page
// that may be.
type LookFacts struct {
	Hidden    bool // the tab isn't shown
	Sensitive bool // SensitiveHost of the page's address
	Loading   bool // the page hasn't finished loading
	// Payment: a checkout, a control that pays or places an order, a frame
	// PaymentFrameOf matches, or any drawn card field, filled or empty.
	Payment    bool
	Code       bool // a drawn code field
	SecretText bool // SecretInText of what the page shows, read unmasked
	Unmeasured bool // a cover couldn't be measured, or moved between the two measures
}

// LookWhy is why no picture is taken, the first that holds in the vector's
// order, or "" when one may be.
func LookWhy(f LookFacts) string {
	switch {
	case f.Hidden:
		return LookHidden
	case f.Sensitive:
		return LookSensitive
	case f.Loading:
		return LookUncovered
	case f.Payment:
		return LookPayment
	case f.Code:
		return LookCode
	case f.SecretText:
		return LookSecretText
	case f.Unmeasured:
		return LookUncovered
	}
	return ""
}

// Box is a rectangle on the viewport, in CSS pixels.
type Box struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// BoxOfQuad is the rectangle around a quad (x1,y1 … x4,y4), as
// DOM.getContentQuads gives one.
func BoxOfQuad(q []float64) (Box, bool) {
	if len(q) != 8 {
		return Box{}, false
	}
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for i := 0; i < 8; i += 2 {
		x, y := q[i], q[i+1]
		if math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) {
			return Box{}, false
		}
		minX, maxX = math.Min(minX, x), math.Max(maxX, x)
		minY, maxY = math.Min(minY, y), math.Max(maxY, y)
	}
	return Box{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}, true
}

// SameBoxes says two measures of the covers agree: the same boxes in the same
// order, each edge within a pixel. Anything else means the page moved during
// the capture.
func SameBoxes(a, b []Box) bool {
	if len(a) != len(b) {
		return false
	}
	near := func(x, y float64) bool { return math.Abs(x-y) <= 1 }
	for i := range a {
		if !near(a[i].X, b[i].X) || !near(a[i].Y, b[i].Y) || !near(a[i].X+a[i].W, b[i].X+b[i].W) || !near(a[i].Y+a[i].H, b[i].Y+b[i].H) {
			return false
		}
	}
	return true
}

// SecretKind is a field's kind for sight ("password", "card" or "code"), or
// "": both browsers' page-read rules joined (tafs' vectors/page-look.json),
// so anything either reads as secret stays secret. A password is covered on a
// picture; a drawn card or code field means no picture at all. wasPassword
// says the field was ever drawn as type password (a page's show-password
// toggle; the worker marks it data-planque-was-password). label is the text
// of the field's <label>s, which only a password is read by.
func SecretKind(typ, autocomplete, name, id, ariaLabel, placeholder, dataElements, label string, wasPassword bool) string {
	ac := autocomplete
	nm := name + " " + id + " " + ariaLabel + " " + dataElements
	names := name + " " + id + " " + ariaLabel + " " + placeholder + " " + dataElements
	words := " " + NameWords(names) + " "
	held := func(words string, list []string) bool {
		for _, w := range list {
			if strings.Contains(words, " "+w+" ") {
				return true
			}
		}
		return false
	}
	pw := names + " " + label
	pwWords := " " + NameWords(pw) + " "
	passwordNamed := func() bool {
		if lookPasswordNames.MatchString(pw) || held(pwWords, LookPasswordWords) {
			return true
		}
		for _, p := range LookPasswordPhrases {
			if PhraseHeld(pwWords, p) {
				return true
			}
		}
		return false
	}
	t := strings.ToLower(typ)
	switch {
	case t == "password" || lookPasswordAC.MatchString(ac) || (!lookNotTypable[t] && (wasPassword || passwordNamed())):
		return "password"
	case lookCardAC.MatchString(ac) || lookCardNames.MatchString(nm) || held(words, LookCardWords):
		return "card"
	case lookCodeAC.MatchString(ac) || lookCodeNames.MatchString(nm) || held(words, LookCodeWords):
		return "code"
	}
	return ""
}

// lookNotTypable are the input types no password is typed into: a box to
// tick, a choice or a button.
var lookNotTypable = map[string]bool{"checkbox": true, "radio": true, "hidden": true, "submit": true, "button": true, "image": true, "reset": true, "file": true, "range": true, "color": true}

// NameWords is a field's names as words (vectors/page-look.json, words):
// split at every character that isn't a letter, a mark (which belongs to the
// letter before it) or a decimal digit, between a letter and a digit, before
// an upper-case letter after one that isn't,
// and before an upper-case letter after one when a letter that isn't
// follows; lower-cased, joined by single spaces. pinCode, PINCode and
// pin_code are each "pin code".
func NameWords(s string) string {
	class := func(r rune) int {
		switch {
		case unicode.IsLetter(r) || unicode.Is(unicode.M, r):
			return 1
		case unicode.Is(unicode.Nd, r):
			return 2
		}
		return 0
	}
	rs := []rune(s)
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for i, r := range rs {
		k := class(r)
		if k == 0 {
			flush()
			continue
		}
		if len(cur) > 0 {
			p := cur[len(cur)-1]
			nextLower := i+1 < len(rs) && class(rs[i+1]) == 1 && !unicode.IsUpper(rs[i+1])
			if class(p) != k || (k == 1 && unicode.IsUpper(r) && (!unicode.IsUpper(p) || nextLower)) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return strings.Join(words, " ")
}

// LookLabelsMost and LookLabelChars bound the label text a field is read by
// (vectors/page-look.json labels): its first 8 <label>s in tree order, each
// cut to its first 256 code points, so a page of nested labels costs a
// bounded read.
const (
	LookLabelsMost = 8
	LookLabelChars = 256
)

// CutLabel is one label's text cut to LookLabelChars code points.
func CutLabel(s string) string {
	n := 0
	for i := range s {
		if n == LookLabelChars {
			return s[:i]
		}
		n++
	}
	return s
}

// PhraseHeld says words (a field's NameWords, with a space before and
// after) hold a password phrase: one in Latin, Cyrillic or Greek letters
// where a word starts, any other anywhere, since Chinese, Japanese, Thai,
// Khmer and Lao don't put spaces between words, and Korean, Hebrew and Arabic
// join particles on.
func PhraseHeld(words, phrase string) bool {
	r, _ := utf8.DecodeRuneInString(phrase)
	if unicode.In(r, unicode.Latin, unicode.Cyrillic, unicode.Greek) {
		return strings.Contains(words, " "+phrase)
	}
	return strings.Contains(words, phrase)
}

// LookPasswordWords and LookPasswordPhrases are the vector's password lists:
// whole words, and the word for a password in the apps' languages, from their
// own strings.
var (
	LookPasswordWords   = []string{"pass", "pw", "mdp", "motdepasse"}
	LookPasswordPhrases = []string{
		"contrasenya", "contraseña", "fjalëkalim", "fjalëkalimi", "geslo", "hasło", "heslo", "jelszó", "kata sandi", "kennwort",
		"lozinka", "mot de passe", "mật khẩu", "palavra passe", "parol", "parola", "parola d accesso", "parole", "parolă", "parool",
		"passphrase", "password", "passwort", "salasõna", "senha", "slaptažodis", "wachtwoord", "zaporka", "şifre", "şifrə",
		"κωδικός πρόσβασης", "συνθηματικό", "лозинка", "нууц үг", "парола", "пароль", "գաղտնաբառ", "סיסמא", "סיסמה", "كلمة السر",
		"كلمة المرور", "پاس ورڈ", "पासवर्ड", "পাসওয়ার্ড", "รหัสผ่าน", "ລະຫັດຜ່ານ", "პაროლი", "ពាក្យសម្ងាត់", "パスワード", "密码", "密碼",
		"비밀번호", "암호", "contrasena", "haslo", "sifre",
	}
)

// LookCardWords and LookCodeWords are the vector's word lists, entry for
// entry (its test holds them equal): a field whose words hold one is a card
// or a code field.
var (
	LookCardWords = []string{"card no", "cardno", "credit card", "creditcard", "ccn"}
	LookCodeWords = []string{"otp", "totp", "pin", "pincode", "passcode", "token", "2 fa", "tfa", "mfa", "one time", "two factor",
		"verification code", "confirmation code", "auth code", "login code", "access code", "sms code"}
)

// The vector's patterns, word for word (its test holds them equal), each
// matched without regard to case.
const (
	lookPasswordACSrc    = `current-password|new-password`
	lookPasswordNamesSrc = `passw(or)?d|passwd|pwd|passphrase`
	lookCardACSrc        = `cc-number|cc-csc|cc-exp`
	lookCardNamesSrc     = `card.?number|cardnum|cc.?num|cvc|cvv|csc|card.?code|security.?code|expir|exp.?date|cc-?exp|pan\b`
	lookCodeACSrc        = `one-time-code`
	lookCodeNamesSrc     = `otp|one.?time|verification.?code|2fa|mfa|sms.?code|auth.?code|passcode|pin\b`
	lookPayFramesSrc     = `stripe|paypal|adyen|braintree|checkout\.com|klarna|mollie|squareup|worldpay|payment|card|pay\.google\.com|apple\.com/apple-pay`
)

var (
	lookPasswordAC    = regexp.MustCompile(`(?i)` + lookPasswordACSrc)
	lookPasswordNames = regexp.MustCompile(`(?i)` + lookPasswordNamesSrc)
	lookCardAC        = regexp.MustCompile(`(?i)` + lookCardACSrc)
	lookCardNames     = regexp.MustCompile(`(?i)` + lookCardNamesSrc)
	lookCodeAC        = regexp.MustCompile(`(?i)` + lookCodeACSrc)
	lookCodeNames     = regexp.MustCompile(`(?i)` + lookCodeNamesSrc)
	lookPayFrames     = regexp.MustCompile(`(?i)` + lookPayFramesSrc)
)

// PaymentFrameOf says a frame is a payment provider's, by its src, name and
// title joined: a page that embeds one takes a payment.
func PaymentFrameOf(src, name, title string) bool {
	return lookPayFrames.MatchString(src + " " + name + " " + title)
}

//go:embed chrome-sensitive.json
var sensitiveJSON []byte

var sensitive = func() struct {
	sites  []string
	labels *regexp.Regexp
} {
	var v struct {
		Sites  []string `json:"sites"`
		Labels string   `json:"labels"`
	}
	if err := json.Unmarshal(sensitiveJSON, &v); err != nil || len(v.Sites) == 0 || v.Labels == "" {
		panic("browser: chrome-sensitive.json can't be read")
	}
	return struct {
		sites  []string
		labels *regexp.Regexp
	}{v.Sites, regexp.MustCompile(`(?i)` + v.Labels)}
}()

// SensitiveHost says a host is a sensitive site, as the owner's Chrome reads
// it (tafs' vectors/chrome-sensitive.json, copied byte for byte): one of its
// sites or their subdomains, or a host with one of its labels. No picture of
// one is taken, whatever the grant allows.
func SensitiveHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	if h == "" {
		return false
	}
	for _, s := range sensitive.sites {
		if h == s || strings.HasSuffix(h, "."+s) {
			return true
		}
	}
	return sensitive.labels.MatchString(h)
}

// TakesPayment says a page takes a payment, so no picture of it goes to the
// model, covered or not: it's a checkout, it embeds a payment provider's
// frame, a control on it pays or places an order, or a card field on it
// holds a value.
func TakesPayment(p Page) bool {
	if p.Checkout != nil || p.PaymentFrame {
		return true
	}
	for _, c := range p.Controls {
		if c.PlacesOrder {
			return true
		}
	}
	for _, f := range p.Fields {
		if f.Kind == "card" && f.Filled {
			return true
		}
	}
	return false
}

// HasCodeField says a page has a one-time-code field anywhere.
func HasCodeField(p Page) bool {
	for _, f := range p.Fields {
		if f.Kind == "code" {
			return true
		}
	}
	return false
}

// SecretInText says a page's text holds what pixels can't be masked of: a
// full card number (MaskText's rule), an IBAN that passes its check, a
// key-shaped string, or an address written out with a credential in it
// (MaskURL's rule, or a user and password). A link's own address isn't
// drawn, so only addresses in the text count. A false match costs only the
// picture.
func SecretInText(p Page) bool {
	for _, raw := range []string{p.Text, p.Title} {
		// A card number is MaskText's to find, on the text as it came: its
		// runs read every decimal digit and separator, the same tables as
		// the owner's Chrome. IBANs, keys and credentials are read twice: on
		// the text as it came, where a zero-width or soft-hyphen character
		// still marks the edge of a word, and on a folded copy, where it no
		// longer splits one.
		if MaskText(raw) != raw {
			return true
		}
		for _, s := range []string{raw, sightText(raw)} {
			if hasIBAN(ibanText(s)) || hasKey(s) || hasCredentialURL(s) {
				return true
			}
		}
	}
	return false
}

// sightText is a copy of s as a reader sees it, for SecretInText's checks
// only, never answered: an invisible character (Cf: a zero-width space, a
// soft hyphen; or a combining mark, M) is dropped; every space separator (Zs:
// a no-break space, a narrow one) and whitespace is a space, runs of them one
// space; fullwidth letters and every decimal digit (Nd: fullwidth,
// Arabic-Indic, Devanagari, …) are their ASCII ones. It only joins or folds,
// so whatever the text matched before, it still matches. Linear in s.
func sightText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	var runFrom, runTo rune = -1, -1 // the last run of Nd digits met: [runFrom, runTo]
	for _, r := range s {
		switch {
		case r < 0x80:
			if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v' {
				if !space {
					b.WriteByte(' ')
				}
				space = true
				continue
			}
		case unicode.Is(unicode.Cf, r) || unicode.Is(unicode.M, r):
			continue
		case unicode.Is(unicode.Z, r) || unicode.IsSpace(r):
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		case r >= 0xFF21 && r <= 0xFF3A:
			r = 'A' + r - 0xFF21
		case r >= 0xFF41 && r <= 0xFF5A:
			r = 'a' + r - 0xFF41
		case unicode.Is(unicode.Nd, r):
			// Unicode's decimal digits come in whole blocks of ten, zero
			// first, some back to back (the mathematical ones): a digit's
			// value is its distance from its run's start, mod ten.
			if r < runFrom || r > runTo {
				runFrom, runTo = r, r
				for r-runFrom < 100 && unicode.Is(unicode.Nd, runFrom-1) {
					runFrom--
				}
				for runTo-r < 100 && unicode.Is(unicode.Nd, runTo+1) {
					runTo++
				}
			}
			r = '0' + (r-runFrom)%10
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// ibanText is a sightText copy upper-cased, with every dash, dot, slash and
// underscore between its characters a space, runs of spaces one: ibanRun
// takes one space between an IBAN's characters, so "fr76-3000-6000-…" reads
// as the IBAN it is, and a word beside it stays a word.
func ibanText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range strings.ToUpper(s) {
		if r == ' ' || r == '-' || r == '.' || r == '/' || r == '_' || unicode.Is(unicode.Pd, r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

var urlInText = regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>]+`)

func hasCredentialURL(s string) bool {
	// Any scheme's address with a password in its user info: postgres://user:pass@, redis://:pass@ (MaskSecrets).
	if schemeUserInfo.MatchString(s) {
		return true
	}
	for _, u := range urlInText.FindAllString(s, -1) {
		u = strings.TrimRight(u, ".,;:!?)]}")
		if strings.Contains(strings.SplitN(strings.SplitN(u, "://", 2)[1], "/", 2)[0], "@") {
			return true
		}
		if maskedInURL("https://" + strings.SplitN(u, "://", 2)[1]) {
			return true
		}
	}
	return false
}

// maskedInURL says MaskURL masks something of an https address: a path segment, a parameter or a fragment piece
// (each written as the escaped mask), or a fragment carrying a token (dropped). An address MaskURL only writes as a
// browser does (its host in lower case, an empty path as /, https's port dropped) carries no credential, so it isn't
// one, and the text shows it as written: the owner's Chrome does the same (vectors/text-secret-mask.json).
func maskedInURL(https string) bool {
	m := MaskURL(https)
	if m == "" {
		return false
	}
	if strings.Contains(m, url.PathEscape(maskedValue)) {
		return true
	}
	_, frag, ok := strings.Cut(https, "#")
	return ok && credentialFragment.MatchString(frag)
}

var (
	ibanRun = regexp.MustCompile(`\b[A-Z]{2}[0-9]{2}(?: ?[A-Z0-9]){11,30}\b`)
	// keyPrefix are known key and token prefixes; keyRun an unbroken run of 32
	// or more letters, digits, _ or - that mixes letters and digits.
	// The second group are prefixes common enough as words or names (npm_config_cache) that each needs its own
	// token's length: Anthropic's and OpenAI's keys, npm's, PyPI's, Hugging Face's, Slack's app tokens and Shopify's.
	keyPrefix = regexp.MustCompile(`\b(?:(?:sk_live_|sk_test_|rk_live_|rk_test_|whsec_|AKIA|ASIA|ghp_|gho_|ghs_|ghu_|github_pat_|glpat-|xox[abposr]-|AIza|ya29\.|SG\.|eyJ[A-Za-z0-9_-]{8,}\.)[A-Za-z0-9_.-]{8,}` +
		`|sk-ant-[A-Za-z0-9_-]{20,}|sk-proj-[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9_-]{40,}|npm_[A-Za-z0-9]{36,}|pypi-[A-Za-z0-9_-]{50,}` +
		`|hf_[A-Za-z0-9]{30,}|xapp-[0-9]-[A-Za-z0-9-]{20,}|shp(?:at|ss|ca|pa)_[A-Fa-f0-9]{32})`)
	keyRun = regexp.MustCompile(`[A-Za-z0-9_-]{32,}`)
)

func hasIBAN(s string) bool {
	for _, m := range ibanRun.FindAllString(s, -1) {
		if ibanValid(strings.ReplaceAll(m, " ", "")) {
			return true
		}
	}
	return false
}

// ibanValid is ISO 13616's check: the first four characters moved to the end,
// letters as 10 to 35, the number mod 97 is 1.
func ibanValid(s string) bool {
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	var d strings.Builder
	for _, r := range s[4:] + s[:4] {
		switch {
		case r >= '0' && r <= '9':
			d.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			d.WriteString(big.NewInt(int64(r - 'A' + 10)).String())
		default:
			return false
		}
	}
	n, ok := new(big.Int).SetString(d.String(), 10)
	return ok && new(big.Int).Mod(n, big.NewInt(97)).Int64() == 1
}

func hasKey(s string) bool {
	if keyPrefix.MatchString(s) {
		return true
	}
	for _, m := range keyRun.FindAllString(s, -1) {
		if strings.ContainsAny(m, "0123456789") && strings.IndexFunc(m, func(r rune) bool { return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' }) >= 0 {
			return true
		}
	}
	return false
}

// LookMaxWidth and LookMaxBytes bound a picture: under the runtime's limits
// (1 MB, 3000 px a side), so it's never dropped as too big.
const (
	LookMaxWidth = 1280
	LookMaxBytes = 1 << 20
)

// Covered is img with an opaque box over each of boxes, scaled from CSS
// pixels by scale (the image's pixels per CSS pixel), each grown by a pixel
// on every side so an edge rounded away still covers, then cut to at most
// LookMaxWidth wide and encoded as a JPEG of at most maxBytes (LookMaxBytes
// when 0): the quality steps down first, then the width, to no less than
// lookMinWidth. It's drawn here, onto the decoded image, so nothing on the
// page can move or remove a cover.
func Covered(img image.Image, boxes []Box, scale float64, maxBytes int) ([]byte, bool) {
	if maxBytes <= 0 || maxBytes > LookMaxBytes {
		maxBytes = LookMaxBytes
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	ink := image.NewUniform(color.RGBA{0x20, 0x20, 0x20, 0xff})
	for _, x := range boxes {
		r := image.Rect(int(math.Floor(x.X*scale))-1, int(math.Floor(x.Y*scale))-1, int(math.Ceil((x.X+x.W)*scale))+1, int(math.Ceil((x.Y+x.H)*scale))+1)
		draw.Draw(out, r.Intersect(out.Bounds()), ink, image.Point{}, draw.Src)
	}
	for w := min(out.Bounds().Dx(), LookMaxWidth); w >= lookMinWidth || w == out.Bounds().Dx(); w = w * 3 / 4 {
		shown := out
		if w < out.Bounds().Dx() {
			shown = shrink(out, w)
		}
		for _, q := range []int{70, 55, 40, 30} {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, shown, &jpeg.Options{Quality: q}); err != nil {
				return nil, false
			}
			if buf.Len() <= maxBytes {
				return buf.Bytes(), true
			}
		}
	}
	return nil, false
}

// PictureScale is a picture's pixels per CSS pixel, for a picture imgW by
// imgH of a window innerW by innerH CSS pixels (its scrollbars included).
// ok is false when either is empty or the two axes disagree by more than a
// pixel's rounding: a cover drawn at a scale that's off misses its field's edge.
func PictureScale(imgW, imgH int, innerW, innerH float64) (float64, bool) {
	if imgW <= 0 || imgH <= 0 || !(innerW > 0) || !(innerH > 0) || math.IsInf(innerW, 0) || math.IsInf(innerH, 0) {
		return 0, false
	}
	sx, sy := float64(imgW)/innerW, float64(imgH)/innerH
	if math.Abs(float64(imgW)-innerW*sy) > 1 || math.Abs(float64(imgH)-innerH*sx) > 1 {
		return 0, false
	}
	return sx, true
}

// lookMinWidth is the narrowest a picture is cut to fit its bytes: any
// narrower and it's no use to read.
const lookMinWidth = 480

// shrink is img scaled to width w by averaging the source pixels each target
// pixel covers: a cover stays a cover, never thinned to nothing.
func shrink(img *image.RGBA, w int) *image.RGBA {
	sb := img.Bounds()
	h := int(math.Round(float64(sb.Dy()) * float64(w) / float64(sb.Dx())))
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	fx, fy := float64(sb.Dx())/float64(w), float64(sb.Dy())/float64(h)
	for y := 0; y < h; y++ {
		y0, y1 := int(float64(y)*fy), int(math.Ceil(float64(y+1)*fy))
		for x := 0; x < w; x++ {
			x0, x1 := int(float64(x)*fx), int(math.Ceil(float64(x+1)*fx))
			var r, g, bl, n uint32
			for yy := y0; yy < y1 && yy < sb.Dy(); yy++ {
				for xx := x0; xx < x1 && xx < sb.Dx(); xx++ {
					c := img.RGBAAt(xx, yy)
					r, g, bl, n = r+uint32(c.R), g+uint32(c.G), bl+uint32(c.B), n+1
				}
			}
			if n > 0 {
				out.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), 0xff})
			}
		}
	}
	return out
}

// ErrRefUnknown is a picture asked of a ref the page doesn't have.
var ErrRefUnknown = errors.New("ref_unknown")

// LookRef is a ref a picture scrolls to: a field, control or link of the
// page read (page.js's refs).
var LookRef = regexp.MustCompile(`^[fcl][0-9]{1,6}$`)

// Picturer is a session that takes a covered picture of its page: a JPEG of
// at most maxBytes, or why there's none (one of the Look reasons).
type Picturer interface {
	Covered(ctx context.Context, ref string, maxBytes int) ([]byte, string, error)
}

// Held is a session's last covered picture as Covered answered it (a JPEG,
// or why there's none), and when.
type Held struct {
	JPEG []byte    `json:"jpeg,omitempty"`
	Why  string    `json:"why,omitempty"`
	At   time.Time `json:"at"`
}

// Watcher is a Picturer that keeps its last answer, in the worker's memory
// only, for the owner's watch of a run: LastCovered reads it without
// touching the page or waiting for a step that runs, and ok is false before
// any picture or once the session is gone.
type Watcher interface {
	Picturer
	LastCovered(ctx context.Context) (h Held, ok bool, err error)
}
