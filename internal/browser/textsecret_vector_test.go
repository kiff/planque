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
	textSecretVectorSHA256 = "f8adbd4cfa0067b7c3fe8f2b46278ed38a816f1f4a1b8813817b71bdc52bd6f2"
)

type textSecretVector struct {
	Mask            string              `json:"mask"`
	CredentialWords map[string][]string `json:"credential_words"`
	JoinedLanguages []string            `json:"joined_languages"`
	PasswordWords   orderedLists        `json:"password_words"`
	PasswordIs      orderedLists        `json:"password_is"`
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
	// The stated-password words, language by language in the vector's order, which decides which is tried first.
	if len(v.PasswordWords) != len(statedLangs) || len(v.PasswordIs) != len(statedLangs) {
		t.Errorf("statedLangs has %d languages, the vector's password_words %d and password_is %d", len(statedLangs), len(v.PasswordWords), len(v.PasswordIs))
	}
	for i, l := range statedLangs {
		if i >= len(v.PasswordWords) || i >= len(v.PasswordIs) {
			break
		}
		w, is := v.PasswordWords[i], v.PasswordIs[i]
		if w.key != l.Lang || is.key != l.Lang || !slices.Equal(w.list, l.Words) || !slices.Equal(is.list, l.Is) {
			t.Errorf("statedLangs[%d] = %s %q %q, the vector's %s %q and %s %q", i, l.Lang, l.Words, l.Is, w.key, w.list, is.key, is.list)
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
		"A_B_C_D_E_F_G_H_",                        // an env-style name that never ends
		"x://a:b/c",                               // user info that never reaches its @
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
