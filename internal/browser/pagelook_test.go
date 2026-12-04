package browser

import (
	"encoding/json"
	"math"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// testdata/page-look.json is tafs' vectors/page-look.json, copied byte for
// byte: when a taf may see a picture of its page, the same in the hosted
// browser and the owner's Chrome.
type pageLookVector struct {
	Why           []string                   `json:"why"`
	Kinds         map[string]json.RawMessage `json:"kinds"`
	Labels        struct{ Most, Chars int }  `json:"labels"`
	PaymentFrames string                     `json:"payment_frames"`
	Words         []struct {
		Name  string `json:"name"`
		Words string `json:"words"`
	} `json:"words"`
	Fields []struct {
		Name   string            `json:"name"`
		Attrs  map[string]string `json:"attrs"`
		Expect struct {
			Kind string `json:"kind"`
		} `json:"expect"`
	} `json:"fields"`
	Frames []struct {
		Name   string            `json:"name"`
		Frame  map[string]string `json:"frame"`
		Expect struct {
			Payment bool `json:"payment"`
		} `json:"expect"`
	} `json:"frames"`
	Texts []struct {
		Name   string `json:"name"`
		Text   string `json:"text"`
		Expect struct {
			Secret bool `json:"secret"`
		} `json:"expect"`
	} `json:"texts"`
	Pages []struct {
		Name string `json:"name"`
		Page struct {
			Host        string `json:"host"`
			Hidden      bool   `json:"hidden"`
			Loaded      bool   `json:"loaded"`
			Checkout    bool   `json:"checkout"`
			PlacesOrder bool   `json:"places_order"`
			Fields      []struct {
				Ref   string            `json:"ref"`
				Attrs map[string]string `json:"attrs"`
			} `json:"fields"`
			Frames []struct {
				Ref        string `json:"ref"`
				Src        string `json:"src"`
				Name       string `json:"name"`
				Title      string `json:"title"`
				SameOrigin bool   `json:"same_origin"`
			} `json:"frames"`
			TextSecret bool `json:"text_secret"`
			Measured   bool `json:"measured"`
		} `json:"page"`
		Expect struct {
			Look   string   `json:"look"`
			Covers []string `json:"covers"`
		} `json:"expect"`
	} `json:"pages"`
}

func readPageLook(t *testing.T) pageLookVector {
	t.Helper()
	raw, err := os.ReadFile("testdata/page-look.json")
	if err != nil {
		t.Fatal(err)
	}
	var v pageLookVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func kindOfAttrs(a map[string]string) string {
	return SecretKind(a["type"], a["autocomplete"], a["name"], a["id"], a["aria-label"], a["placeholder"], a["data-elements"], CutLabel(a["label"]), a["was_password"] == "true")
}

// The patterns are the vector's, word for word, and its refusals are ours.
func TestPageLookPatternsAreTheVectors(t *testing.T) {
	v := readPageLook(t)
	for k, want := range map[string]string{
		"password_autocomplete": lookPasswordACSrc, "password_names": lookPasswordNamesSrc, "card_autocomplete": lookCardACSrc,
		"card_names": lookCardNamesSrc, "code_autocomplete": lookCodeACSrc, "code_names": lookCodeNamesSrc,
	} {
		var got string
		if json.Unmarshal(v.Kinds[k], &got) != nil || got != want {
			t.Errorf("kinds.%s is %q here, %s in the vector", k, want, v.Kinds[k])
		}
	}
	for k, want := range map[string][]string{"password_words": LookPasswordWords, "password_phrases": LookPasswordPhrases, "card_words": LookCardWords, "code_words": LookCodeWords} {
		var got []string
		if json.Unmarshal(v.Kinds[k], &got) != nil || !slices.Equal(got, want) {
			t.Errorf("kinds.%s is %q here, %s in the vector", k, want, v.Kinds[k])
		}
	}
	if v.Labels.Most != LookLabelsMost || v.Labels.Chars != LookLabelChars {
		t.Errorf("labels: %d and %d here, %+v in the vector", LookLabelsMost, LookLabelChars, v.Labels)
	}
	if len(v.Kinds) != 10 {
		t.Errorf("the vector has %d kinds", len(v.Kinds))
	}
	if len(v.Words) == 0 {
		t.Error("the vector has no words")
	}
	for _, w := range v.Words {
		if got := NameWords(w.Name); got != w.Words {
			t.Errorf("words of %q: %q, want %q", w.Name, got, w.Words)
		}
	}
	if v.PaymentFrames != lookPayFramesSrc {
		t.Errorf("payment_frames is %q here, %q in the vector", lookPayFramesSrc, v.PaymentFrames)
	}
	for _, why := range v.Why {
		if !LookReason(why) {
			t.Errorf("%s isn't a look reason", why)
		}
	}
}

func TestPageLookFieldsFramesAndTexts(t *testing.T) {
	v := readPageLook(t)
	for _, f := range v.Fields {
		if got := kindOfAttrs(f.Attrs); got != f.Expect.Kind {
			t.Errorf("field %s: %q, want %q", f.Name, got, f.Expect.Kind)
		}
	}
	for _, f := range v.Frames {
		if got := PaymentFrameOf(f.Frame["src"], f.Frame["name"], f.Frame["title"]); got != f.Expect.Payment {
			t.Errorf("frame %s: %v", f.Name, got)
		}
	}
	for _, x := range v.Texts {
		if got := SecretInText(Page{Text: x.Text}); got != x.Expect.Secret {
			t.Errorf("text %s: %v, want %v", x.Name, got, x.Expect.Secret)
		}
	}
}

// Each page, through LookWhy, with the worker's covers: drawn password
// fields and other origins' frames, in the page's order.
func TestPageLookPages(t *testing.T) {
	v := readPageLook(t)
	for _, c := range v.Pages {
		p := c.Page
		f := LookFacts{Hidden: p.Hidden, Sensitive: SensitiveHost(p.Host), Loading: !p.Loaded, Payment: p.Checkout || p.PlacesOrder,
			SecretText: p.TextSecret, Unmeasured: !p.Measured}
		covers := []string{}
		for _, x := range p.Fields {
			switch kindOfAttrs(x.Attrs) {
			case "password":
				covers = append(covers, x.Ref)
			case "card":
				f.Payment = true
			case "code":
				f.Code = true
			}
		}
		for _, x := range p.Frames {
			if PaymentFrameOf(x.Src, x.Name, x.Title) {
				f.Payment = true
			}
			if !x.SameOrigin {
				covers = append(covers, x.Ref)
			}
		}
		got := LookWhy(f)
		if got != c.Expect.Look {
			t.Errorf("%s: %q, want %q", c.Name, got, c.Expect.Look)
			continue
		}
		if got == "" && !slices.Equal(covers, c.Expect.Covers) {
			t.Errorf("%s: covers %v, want %v", c.Name, covers, c.Expect.Covers)
		}
	}
}

// The sensitive sites are the owner's Chrome's: chrome-sensitive.json, copied
// byte for byte from tafs' vectors, with every sample host read as it says.
func TestSensitiveHostsAreChromes(t *testing.T) {
	var v struct {
		Hosts map[string]bool `json:"hosts"`
	}
	if err := json.Unmarshal(sensitiveJSON, &v); err != nil || len(v.Hosts) == 0 {
		t.Fatal("no sample hosts", err)
	}
	for h, want := range v.Hosts {
		if got := SensitiveHost(h); got != want {
			t.Errorf("%s: %v, want %v", h, got, want)
		}
	}
	u, _ := url.Parse("https://WWW.PayPal.com./signin")
	if !SensitiveHost(u.Hostname()) || SensitiveHost("") {
		t.Error("an address's host, in any case and with a trailing dot, or no host")
	}
}

// SecretInText stays linear: a row of each shape the folds and checks meet
// (digits and spaces, no-break and zero-width spaces, a lowercase IBAN's
// start, fullwidth digits, mathematical digits, and the vector's IBAN and key
// rows), read at 1M characters, takes under twenty times what it takes at
// 100k: linear is ten, quadratic a hundred, and twenty leaves room for a
// machine busy with other packages' tests (a ratio, so a slow or -race run
// doesn't decide it).
func TestSecretInTextIsLinear(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	v := readPageLook(t)
	rows := []string{"4 ", "\u00a0", "\u200b4", "fr76 ", "\uff14\u202f", "\U0001D7D8\U0001D7FF"}
	for _, x := range v.Texts {
		if strings.Contains(x.Name, "no-break spaces") || strings.Contains(x.Name, "zero-width space") {
			rows = append(rows, x.Text+" ")
		}
	}
	of := func(row string, n int) string {
		return strings.Repeat(row, n/len([]rune(row))+1)
	}
	took := func(s string) time.Duration {
		best := time.Duration(math.MaxInt64)
		for range 2 {
			start := time.Now()
			SecretInText(Page{Text: s})
			best = min(best, time.Since(start))
		}
		return best
	}
	for _, row := range rows {
		small, big := took(of(row, 100_000)), took(of(row, 1_000_000))
		if big > 20*small && big > 50*time.Millisecond {
			t.Errorf("%q: 1M characters took %v, 100k took %v", row, big, small)
		}
	}
}
