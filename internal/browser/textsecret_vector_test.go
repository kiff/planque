package browser

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// A secret in a page's text, masked the same by planque and the owner's Chrome: kiff/tafs
// vectors/text-secret-mask.json, vendored byte for byte. Its word lists are credentialWords and credentialJoined, and
// each case's text reads through MaskShown as the vector says.
const (
	textSecretVectorPath = "testdata/text-secret-mask.json"
	// textSecretVectorSHA256 is the vendored file's hash: a copy edited here, not taken again from kiff/tafs, fails.
	textSecretVectorSHA256 = "a469ef46c0565d4ebf0fc1994e8badeffb60342d9f159b35827fdc9734cd13bb"
)

type textSecretVector struct {
	Mask            string              `json:"mask"`
	CredentialWords map[string][]string `json:"credential_words"`
	JoinedLanguages []string            `json:"joined_languages"`
	PasswordWords   orderedLists        `json:"password_words"`
	PasswordIs      orderedLists        `json:"password_is"`
	PinWords        orderedLists        `json:"pin_words"`
	PinIs           orderedLists        `json:"pin_is"`
	Cases           []struct {
		Name   string `json:"name"`
		Text   string `json:"text"`
		Label  string `json:"label"`
		Masked string `json:"masked"`
	} `json:"cases"`
}

func readTextSecretVector(t *testing.T) textSecretVector {
	t.Helper()
	raw, err := os.ReadFile(textSecretVectorPath)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != textSecretVectorSHA256 {
		t.Fatalf("%s isn't the vendored copy (sha256 %x): take it again from kiff/tafs and update the hash", textSecretVectorPath, sum)
	}
	var v textSecretVector
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Cases) == 0 {
		t.Fatalf("the vector: %v, %d cases", err, len(v.Cases))
	}
	return v
}

func TestMaskSecretsMatchesTheSharedVector(t *testing.T) {
	v := readTextSecretVector(t)
	if v.Mask != maskedValue {
		t.Errorf("mask %q, want %q", v.Mask, maskedValue)
	}
	if !maps.EqualFunc(credentialWords, v.CredentialWords, slices.Equal) {
		t.Errorf("credentialWords isn't the vector's credential_words")
	}
	joined := slices.Sorted(maps.Keys(credentialJoined))
	if !slices.Equal(joined, slices.Sorted(slices.Values(v.JoinedLanguages))) {
		t.Errorf("credentialJoined %v isn't the vector's joined_languages %v", joined, v.JoinedLanguages)
	}
	// The stated-password and PIN words, language by language in the vector's order, which decides which is tried
	// first.
	for _, lists := range []struct {
		name  string
		lists orderedLists
		of    func(statedLang) []string
	}{
		{"password_words", v.PasswordWords, func(l statedLang) []string { return l.Words }},
		{"password_is", v.PasswordIs, func(l statedLang) []string { return l.Is }},
		{"pin_words", v.PinWords, func(l statedLang) []string { return l.PinWords }},
		{"pin_is", v.PinIs, func(l statedLang) []string { return l.PinIs }},
	} {
		if len(lists.lists) != len(statedLangs) {
			t.Errorf("statedLangs has %d languages, the vector's %s %d", len(statedLangs), lists.name, len(lists.lists))
		}
		for i, l := range statedLangs {
			if i >= len(lists.lists) {
				break
			}
			if w := lists.lists[i]; w.key != l.Lang || !slices.Equal(w.list, lists.of(l)) {
				t.Errorf("statedLangs[%d] %s = %s %q, the vector's %s %q", i, lists.name, l.Lang, lists.of(l), w.key, w.list)
			}
		}
	}
	masked, kept := 0, 0
	for _, c := range v.Cases {
		if got := MaskShown(c.Text, c.Label); got != c.Masked {
			t.Errorf("%s: MaskShown(%q, %q) = %q, want %q", c.Name, c.Text, c.Label, got, c.Masked)
		}
		if c.Masked == c.Text {
			kept++
		} else {
			masked++
		}
	}
	// Both kinds are pinned: what must be masked, and what must stay as written.
	if masked == 0 || kept == 0 {
		t.Fatalf("%d masked and %d kept: the vector needs both", masked, kept)
	}
}

// Every language the apps ship in has its credential words, and each word is found in a line beside a key-shaped
// run, alone and after a space, as MaskSecrets reads it.
func TestEveryCredentialWordMasksARunBesideIt(t *testing.T) {
	const run = "AbCdEf0123456789AbCdEf0123456789xy"
	for lang, words := range credentialWords {
		if len(words) == 0 {
			t.Errorf("%s has no credential word", lang)
		}
		for _, w := range words {
			for _, text := range []string{w + ": " + run, "x " + w + "\n" + run} {
				if got := MaskSecrets(text, ""); got == text {
					t.Errorf("%s %q: %q kept", lang, w, text)
				}
			}
			if got := MaskSecrets(run, w); got != maskedValue {
				t.Errorf("%s %q as a field's label: %q", lang, w, got)
			}
		}
	}
}

// A page's secrets are masked in everything Mask answers: its title, its text, a field's value (its label counting
// as the word near it), a link's and a control's label. A secret field's value is still removed whole.
func TestMaskMasksSecretsInTheTitleTextFieldsAndLabels(t *testing.T) {
	const key = "sk_live_51Habcdefghijklmnop"
	const run = "AbCdEf0123456789AbCdEf0123456789xy"
	p := Page{
		URL:      "https://dashboard.example/keys",
		Title:    "Key " + key,
		Text:     "Your API keys\n" + run + "\nIBAN FR76 3000 6000 0112 3456 7890 189",
		Fields:   []Field{{Ref: "f1", Kind: "text", Label: "Secret key", Value: run}, {Ref: "f2", Kind: "text", Label: "Name", Value: "Ana"}, {Ref: "f3", Kind: "password", Label: "Password", Value: "hunter2"}},
		Links:    []Link{{Ref: "l1", Label: "Copy " + key, URL: "https://dashboard.example/copy"}},
		Controls: []Control{{Ref: "c1", Label: "Reveal " + key}},
	}
	got := Mask(p, 0)
	if got.Title != "Key [masked]" {
		t.Errorf("title %q", got.Title)
	}
	if got.Text != "Your API keys\n[masked]\nIBAN •••• 0189" {
		t.Errorf("text %q", got.Text)
	}
	if got.Fields[0].Value != maskedValue || got.Fields[1].Value != "Ana" || got.Fields[2].Value != "" || !got.Fields[2].Masked {
		t.Errorf("fields %+v", got.Fields)
	}
	if got.Links[0].Label != "Copy [masked]" || got.Controls[0].Label != "Reveal [masked]" {
		t.Errorf("labels %q %q", got.Links[0].Label, got.Controls[0].Label)
	}
	// The page as read is unchanged: Mask answers a copy.
	if p.Links[0].Label != "Copy "+key || p.Controls[0].Label != "Reveal "+key || p.Fields[0].Value != run {
		t.Errorf("Mask changed the page it was given")
	}
	// The picture's check still reads the page as it came, so the secret still keeps the picture away.
	if !SecretInText(p) {
		t.Errorf("SecretInText no longer sees the key")
	}
}

// An accessibility tree's node names are masked as page text is.
func TestATreeNodesNameIsMaskedAsPageText(t *testing.T) {
	nodes, err := DecodeTree(json.RawMessage(`[{"ref":"n1","role":"text","name":"Token: ghp_16C7e42F292c6912E7710c838347Ae178B4a"}]`))
	if err != nil || len(nodes) != 1 {
		t.Fatalf("%v %+v", err, nodes)
	}
	if nodes[0].Name != "Token: [masked]" {
		t.Fatalf("name %q", nodes[0].Name)
	}
}

// MaskShown reads a long page in one pass, as MaskText does: many runs on one line, a credential word repeated, many
// lines, addresses, IBAN-shaped stretches and an unclosed private key. A million characters take at most
// maskLinearRatio times what a hundred thousand do.
func TestMaskShownIsLinearOnLongText(t *testing.T) {
	for _, unit := range []string{
		"key AbCdEf0123456789AbCdEf0123456789xy ", // a word and a run, all on one line
		"AbCdEf0123456789AbCdEf0123456789xy ",     // runs with no word near them
		"monkey ",                                 // a word inside another word, over and over
		"token\n\n\n",                             // many lines, most of them empty
		"FR76 3000 6000 ",                         // IBAN-shaped, never whole
		"https://a.example/?token=abc123def456 ",  // addresses with a credential
		"-----BEGIN PRIVATE KEY----- ",            // a block that never ends
		"Bearer abc123def456ghi ",                 // Authorization values
		"DB_PASS=hunter2pass ",                    // labelled values
		`dbPassword: "ab`,                         // a quoted value that never closes
		"apiToken = ",                             // a name with no value after it
		"password is Xy7kq2Lm ",                   // a password stated in prose, over and over
		"パスワードは ",                                 // a joined language's password word, with no value
		"password is:\n\n",                        // an is word whose value would be on a later line, over and over
		"Your PIN is 4821 ",                       // a PIN stated in prose
		"A_B_C_D_E_F_G_H_",                        // an env-style name that never ends
		"x://a:b/c",                               // user info that never reaches its @

		"api_key: x!https://a.example/?token=abc123def456 ", // labelled values that run into addresses with a credential
		`password="Xy7kq2Lm"4821`,                           // quoted values with characters glued to them
	} {
		var took [2]time.Duration
		for i, n := range []int{100_000, 1_000_000} {
			long := strings.Repeat(unit, n/len([]rune(unit)))
			for try := 0; try < []int{3, 2}[i]; try++ {
				start := time.Now()
				MaskShown(long, "")
				if d := time.Since(start); try == 0 || d < took[i] {
					took[i] = d
				}
			}
		}
		ratio := float64(took[1]) / float64(took[0])
		switch {
		case ratio > maskLinearRatio:
			t.Errorf("%q repeated: 100k characters %v, 1M %v: ×%.1f, more than ×%v", unit, took[0], took[1], ratio, maskLinearRatio)
		case !raceBuild && took[1] > 3*time.Second:
			t.Errorf("%q repeated to 1M characters: %v, more than 3s", unit, took[1])
		default:
			t.Logf("%q repeated: 100k characters %v, 1M %v: ×%.1f", unit, took[0], took[1], ratio)
		}
	}
}

// A page whose text shows an address with a password, in any scheme, has no picture: its text is masked, and pixels
// can't be.
func TestAnyAddressWithAPasswordKeepsThePictureAway(t *testing.T) {
	for _, text := range []string{"DATABASE_URL=postgres://app:s3cretPass@db.example.com:5432/app", "redis://:hunter2pass@cache.example.com:6379/0"} {
		if !SecretInText(Page{Text: text}) {
			t.Errorf("SecretInText(%q) = false", text)
		}
	}
	if SecretInText(Page{Text: "git clone ssh://git@github.com/acme/repo.git"}) {
		t.Errorf("a user with no password keeps the picture away")
	}
}

// orderedLists is a JSON object of string lists, read in its order.
type orderedLists []struct {
	key  string
	list []string
}

func (o *orderedLists) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	if _, err := dec.Token(); err != nil {
		return err
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return err
		}
		var list []string
		if err := dec.Decode(&list); err != nil {
			return err
		}
		*o = append(*o, struct {
			key  string
			list []string
		}{k.(string), list})
	}
	_, err := dec.Token()
	return err
}

// An IBAN's letters are ASCII's alone, as the extension's /i without u reads them: ſ or the Kelvin sign inside a
// stretch ends it, so what Chrome shows planque shows too. Each case is maskSecrets' answer in main's chrome/src/mask.js.
func TestAnIBANsLettersAreASCIIAsChrome(t *testing.T) {
	for _, c := range []struct{ text, masked string }{
		{"GB82WEST1234ſ5698765432", "GB82WEST1234ſ5698765432"},
		{"GB82WEST1234K5698765432", "GB82WEST1234K5698765432"},
		{"ab12cd34.ſſpassword=4821", "ab12cd34.ſſpassword=4821"},
		{"gb82west12345698765432", "•••• 5432"},
		{"GB82 WEST 1234 5698 7654 32", "•••• 5432"},
	} {
		if got := MaskSecrets(c.text, ""); got != c.masked {
			t.Errorf("MaskSecrets(%q) = %q, Chrome answers %q", c.text, got, c.masked)
		}
	}
}
