package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// Which browser acts submit, as the page decides, and a step's own words
// checked against the page: kiff/tafs vectors/browser-acts.json, vendored
// byte for byte. The owner's Chrome reads the same file (chrome/src/guard.js
// `submitting` and `mismatch`), so a step one side lets run and the other
// refuses fails one of the two suites.
const (
	actsVectorPath   = "testdata/browser-acts.json"
	actsVectorSHA256 = "45dc8925fc435716158805edc99f3fbbdf8a682e24948bb27842fd7e305e7b26"
)

// ActsVector is the vector as both browsers read it. Its marks run through
// the worker's page read (internal/browserworker).
type ActsVector struct {
	SubmitWords map[string][]string `json:"submit_words"`
	Personal    struct {
		Types        []string `json:"types"`
		Autocomplete []string `json:"autocomplete"`
	} `json:"personal"`
	Marks []struct {
		Name     string `json:"name"`
		HTML     string `json:"html"`
		Control  string `json:"control"`
		Field    string `json:"field"`
		Submits  *bool  `json:"submits"`
		Personal *bool  `json:"personal"`
	} `json:"marks"`
	Page  Page `json:"page"`
	Steps []struct {
		Name       string  `json:"name"`
		Act        vecAct  `json:"act"`
		Submitting bool    `json:"submitting"`
		Answer     *string `json:"answer"`
	} `json:"steps"`
}

// vecAct is a step as the extension writes it: a kind, a ref and the step's
// own words.
type vecAct struct {
	Kind    string  `json:"kind"`
	Ref     string  `json:"ref"`
	Value   string  `json:"value"`
	Keys    bool    `json:"keys"`
	Label   *string `json:"label"`
	Submits *bool   `json:"submits"`
	To      *string `json:"to"`
}

// step is the act as planque's Step.
func (a vecAct) step() Step {
	s := Step{Keys: a.Keys}
	switch a.Kind {
	case "fill":
		s.Fill, s.Value = a.Ref, a.Value
	case "press":
		s.Press, s.Key = a.Ref, a.Value
	case "click":
		s.Click = a.Ref
	}
	if a.Label != nil {
		s.Label = *a.Label
	}
	if a.Submits != nil {
		s.Submits = *a.Submits
	}
	if a.To != nil {
		s.To = *a.To
	}
	return s
}

// ReadActsVector reads the vendored copy, failing if it was edited here.
func ReadActsVector(t testing.TB, path string) ActsVector {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != actsVectorSHA256 {
		t.Fatalf("%s isn't the vendored copy (sha256 %x): take it again from kiff/tafs and update the hash", path, sum)
	}
	var v ActsVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Steps) == 0 || len(v.Marks) == 0 {
		t.Fatal("no steps or marks")
	}
	return v
}

// The words a control submits by are the extension's, word for word.
func TestSubmitWordsAreTheExtensions(t *testing.T) {
	v := ReadActsVector(t, actsVectorPath)
	if !reflect.DeepEqual(v.SubmitWords, submitWords) {
		t.Fatalf("submitWords isn't the vector's submit_words:\n%v\n%v", submitWords, v.SubmitWords)
	}
}

// Each step of the vector: whether it submits, as the page decides, and
// planque's answer for its own words. A step that declares no label,
// submits or to is one the extension leaves to planque: planque still
// wants the label the read gave its ref.
func TestEachActsVectorStep(t *testing.T) {
	v := ReadActsVector(t, actsVectorPath)
	for _, c := range v.Steps {
		st := c.Act.step()
		if got := Submitting(v.Page, st); got != c.Submitting {
			t.Errorf("%s: submitting %v, the vector says %v", c.Name, got, c.Submitting)
		}
		want := ""
		if c.Answer != nil {
			want = *c.Answer
		}
		if c.Act.Label == nil && c.Act.Submits == nil && c.Act.To == nil {
			if want != "" {
				t.Fatalf("%s: a step left to planque answers %q in the vector", c.Name, want)
			}
			want = CodeLabelMismatch
		}
		if code, why := Matches(v.Page, st); code != want {
			t.Errorf("%s: %q (%s), the vector says %q", c.Name, code, why, want)
		}
	}
}

// A control's own words make it submit, in each of the vector's languages:
// a refused word or one that sends or books, and never a sort.
func TestControlsSubmitByTheirWords(t *testing.T) {
	for text, want := range map[string]bool{
		"Send": true, "Book now": true, "Delete account": true, "Réserver": true, "Absenden": true, "Guardar": true, "送信する": true,
		"Show more": false, "Sort by price": false, "Order by price": false, "Sender address": false, "Odeslat": false,
	} {
		if got := SubmitsByName(text); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

// A control the read doesn't mark (a type=button "Send", outside any form) submits by its own words alone: Submitting
// says so, and Matches asks the step to say submits: true, while "Show more" beside it submits nothing.
func TestAControlSubmitsByItsWordsInMatches(t *testing.T) {
	p := Page{Controls: []Control{{Ref: "c1", Label: "Send"}, {Ref: "c2", Label: "Show more"}}}
	if !Submitting(p, Step{Click: "c1", Label: "Send"}) {
		t.Error(`a click on an unmarked "Send" isn't submitting`)
	}
	if code, why := Matches(p, Step{Click: "c1", Label: "Send"}); code != CodeLabelMismatch || !strings.Contains(why, "submits: true") {
		t.Errorf(`"Send" without submits: %q (%s), want label_mismatch asking for submits: true`, code, why)
	}
	if code, why := Matches(p, Step{Click: "c1", Label: "Send", Submits: true}); code != "" {
		t.Errorf(`"Send" with submits: %q (%s)`, code, why)
	}
	if Submitting(p, Step{Click: "c2", Label: "Show more"}) {
		t.Error(`"Show more" is submitting`)
	}
	if code, why := Matches(p, Step{Click: "c2", Label: "Show more", Submits: true}); code != CodeLabelMismatch {
		t.Errorf(`"Show more" with submits: %q (%s), want label_mismatch`, code, why)
	}
}
