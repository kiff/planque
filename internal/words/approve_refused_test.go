package words

import (
	"reflect"
	"strings"
	"testing"
)

// Every language planque speaks has every word for a refused approval,
// taking English's values, none left in English or in planque's own English
// terms, and each says what happened.
func TestEveryLanguageHasEveryRefusedWord(t *testing.T) {
	en := reflect.ValueOf(refused["en"])
	for _, lang := range Languages {
		r, ok := refused[lang]
		if !ok {
			t.Fatalf("%s: no words for a refused approval", lang)
		}
		v := reflect.ValueOf(r)
		for i := 0; i < v.NumField(); i++ {
			name := v.Type().Field(i).Name
			got, want := v.Field(i).String(), en.Field(i).String()
			if strings.TrimSpace(got) == "" {
				t.Errorf("%s %s: empty", lang, name)
			}
			if g, w := args(got), args(want); !reflect.DeepEqual(g, w) {
				t.Errorf("%s %s: takes %v, English takes %v", lang, name, g, w)
			}
			if strings.HasSuffix(name, "F") != (len(args(want)) > 0) {
				t.Errorf("%s: a format is named …F, and only a format", name)
			}
			if lang != "en" && got == want {
				t.Errorf("%s %s: left in English", lang, name)
			}
			if lang != "en" && englishLeft.MatchString(got) {
				t.Errorf("%s %s: an English word of planque's own: %q", lang, name, englishLeft.FindString(got))
			}
		}
	}
	for lang := range refused {
		if Code(lang) != lang {
			t.Errorf("%s: words for a language planque doesn't speak", lang)
		}
	}
}

// A language planque doesn't speak reads English's.
func TestApproveRefusedFallsBackToEnglish(t *testing.T) {
	if got := ApproveRefused("xx"); got != refused["en"] {
		t.Errorf("an unspoken language: %+v", got)
	}
}
