package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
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
	actsVectorSHA256 = "fe04f40a2e31e2fb44415af79daa3c095611caacea5b0c0810a31dbc92031522"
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
	// FormPage and FormSteps: a read page with form marks, a step that says
	// form, and its answer (null: it runs). The marks' own pages are the
	// worker's to read (internal/browserworker, `forms`).
	FormPage  Page `json:"form_page"`
	FormSteps []struct {
		Name   string  `json:"name"`
		Act    vecAct  `json:"act"`
		Answer *string `json:"answer"`
	} `json:"form_steps"`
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
	// Form is the step's form as written, kept byte for byte.
	Form json.RawMessage `json:"form"`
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
	case "back":
		s.Back = true
	}
	s.Form = a.Form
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
	if len(v.Steps) == 0 || len(v.Marks) == 0 || len(v.FormSteps) == 0 {
		t.Fatal("no steps, marks or form steps")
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

// Each form step of the vector: planque's answer for a step that says what
// its form sends, against a read whose controls and fields carry the marks
// (the owner's Chrome answers the same, chrome/src/guard.js `formOff`).
func TestEachFormStep(t *testing.T) {
	v := ReadActsVector(t, actsVectorPath)
	if !slices.ContainsFunc(v.FormPage.Controls, func(c Control) bool { return c.Form != nil }) {
		t.Fatal("the form page carries no control's mark: Control.Form isn't read")
	}
	for _, c := range v.FormSteps {
		st := c.Act.step()
		want := ""
		if c.Answer != nil {
			want = *c.Answer
		}
		code, why := Matches(v.FormPage, st)
		if code == "" && c.Act.Kind != "back" {
			// A step that runs gets through the rest of planque's checks too.
			code, why = Refuse(v.FormPage, st)
		}
		if code != want {
			t.Errorf("%s: %q (%s), the vector says %q", c.Name, code, why, want)
		}
	}
}

// A step's form survives planque's read of the call and its relay as
// written: no key added, dropped or reordered, so what the owner's Chrome
// checks is what the taf said.
func TestAStepsFormIsKeptAsWritten(t *testing.T) {
	for _, raw := range []string{
		`{"click":"c1","label":"Go","submits":true,"form":{"method":"get","action":"https://shop.example/search"}}`,
		`{"click":"c1","label":"Go","submits":true,"form":{"action":"https://shop.example/search","method":"GET","target":"_self"}}`,
		`{"click":"c1","label":"Go","submits":true,"form":null}`,
	} {
		var st Step
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != raw {
			t.Errorf("%s came back as %s", raw, out)
		}
	}
	// Said as null, the form is still said: no form a step may name is null.
	var st Step
	_ = json.Unmarshal([]byte(`{"click":"c1","label":"Go","submits":true,"form":null}`), &st)
	v := ReadActsVector(t, actsVectorPath)
	if code, _ := Matches(v.FormPage, st); code != CodeFormMismatch {
		t.Errorf("form: null answered %q", code)
	}
}

// Invariant: a step names a form that says its host alone by that one key and that exact site, and never one whose site can't be read
// Category: what leaves
// Attack: an empty host, a second key, a path, a port, a name's tail or a user in the site, no encryption, a mark of another shape
// Refused: SaidForm takes none of them as a mark, and SameForm finds none the read's
func TestAHostIsNamedExactly(t *testing.T) {
	mark := FormMark{Host: "https://pay.example"}
	for said, want := range map[string]bool{
		`{"host":"https://pay.example"}`:                                  true,
		`{"host":"https://PAY.example"}`:                                  false,
		`{"host":"https://pay.example:443"}`:                              false,
		`{"host":"https://pay.example:8443"}`:                             false,
		`{"host":"https://pay.example/"}`:                                 false,
		`{"host":"https://pay.example/x?y=1"}`:                            false,
		`{"host":"https://shop@pay.example"}`:                             false,
		`{"host":"https://notpay.example"}`:                               false,
		`{"host":"http://pay.example"}`:                                   false,
		`{"host":"pay.example"}`:                                          false,
		`{"host":"https://pay.example","method":"post"}`:                  false,
		`{"host":["https://pay.example"]}`:                                false,
		`{"action":"https://pay.example"}`:                                false,
		`{"method":"get","action":"https://pay.example/","fields":{}}`:    false,
		`{"method":"post","action":"https://pay.example/","enctype":"x"}`: false,
	} {
		if got := SameForm(mark, json.RawMessage(said)); got != want {
			t.Errorf("%s: %v, want %v", said, got, want)
		}
	}
	for _, said := range []string{`{"host":""}`, `{"host":null}`, `{}`} {
		if f, ok := SaidForm(json.RawMessage(said)); ok || SameForm(FormMark{}, json.RawMessage(said)) {
			t.Errorf("%s is taken as a mark: %+v", said, f)
		}
	}
}

// Invariant: a mark that says its host alone is that one key wherever it's written, and what comes from a browser with more in it is no such mark
func TestAHostMarkIsOneKey(t *testing.T) {
	for _, c := range []struct {
		sent string
		want string // what planque keeps and gives the taf, "" for no mark
	}{
		{`{"host":"https://pay.example"}`, `{"host":"https://pay.example"}`},
		{`{"host":""}`, `{"host":""}`},
		{`{"host":"https://pay.example/ship?street=1"}`, `{"host":""}`},
		{`{"host":"http://pay.example"}`, `{"host":""}`},
		{`{"host":"https://pay.example","fields":{"street":1}}`, ""},
		{`{"host":"https://pay.example","action":"https://pay.example/x"}`, ""},
		{`{"method":"get","action":"https://pay.example/x"}`, `{"method":"get","action":"https://pay.example/x"}`},
		{`null`, ""},
	} {
		var f *FormMark
		if err := json.Unmarshal([]byte(c.sent), &f); err != nil {
			t.Fatal(err)
		}
		got := ""
		if m := maskForm(f); m != nil {
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			got = string(b)
		}
		if got != c.want {
			t.Errorf("%s is kept as %q, want %q", c.sent, got, c.want)
		}
	}
}

// SameForm is exact: lower-case method, the same action, both strings, and
// no other key.
func TestSameFormIsExact(t *testing.T) {
	mark := FormMark{Method: "get", Action: "https://shop.example/search"}
	for said, want := range map[string]bool{
		`{"method":"get","action":"https://shop.example/search"}`:     true,
		`{"action":"https://shop.example/search","method":"get"}`:     true,
		`{"method":"GET","action":"https://shop.example/search"}`:     false,
		`{"method":"get","action":"https://shop.example/search/"}`:    false,
		`{"method":"get","action":"https://shop.example/search?q=1"}`: false,
		`{"method":"get"}`: false,
		`{"method":"get","action":"https://shop.example/search","target":"_self"}`: false,
		`{"method":"get","action":null}`:                                           false,
		`{"method":["get"],"action":"https://shop.example/search"}`:                false,
		`"get https://shop.example/search"`:                                        false,
		`null`:                                                                     false,
	} {
		if got := SameForm(mark, json.RawMessage(said)); got != want {
			t.Errorf("%s: %v, want %v", said, got, want)
		}
	}
}

// A read's mark is masked as any address is, and one that isn't https, or
// whose method isn't get, post or dialog, is dropped: no step can name it.
func TestAMarkIsMaskedAndHeldToHTTPS(t *testing.T) {
	p := Mask(Page{
		Controls: []Control{
			{Ref: "c1", Label: "Go", Submits: true, Form: &FormMark{Method: "get", Action: "https://shop.example/search"}},
			{Ref: "c2", Label: "Plain", Submits: true, Form: &FormMark{Method: "get", Action: "http://shop.example/search"}},
			{Ref: "c3", Label: "Odd", Submits: true, Form: &FormMark{Method: "put", Action: "https://shop.example/search"}},
			{Ref: "c4", Label: "Token", Submits: true, Form: &FormMark{Method: "post", Action: "https://user:pw@shop.example/s"}},
		},
		Fields: []Field{{Ref: "f1", Label: "Find", Kind: "text", Form: &FormMark{Method: "get", Action: "javascript:alert(1)"}}},
	}, 0)
	if f := p.Controls[0].Form; f == nil || !f.Same(FormMark{Method: "get", Action: "https://shop.example/search"}) {
		t.Errorf("c1: %+v", f)
	}
	for _, i := range []int{1, 2} {
		if p.Controls[i].Form != nil {
			t.Errorf("%s keeps %+v", p.Controls[i].Ref, p.Controls[i].Form)
		}
	}
	if f := p.Controls[3].Form; f == nil || strings.Contains(f.Action, "pw") {
		t.Errorf("c4's credentials aren't masked: %+v", f)
	}
	if p.Fields[0].Form != nil {
		t.Errorf("f1 keeps %+v", p.Fields[0].Form)
	}
}

// What a press sends is kept with a read, for a late yes, and never in what a
// taf reads: a digest of a short hidden value could be guessed from it. Nor is
// a field's name in the page's markup, which planque holds a request to.
func TestWhatAPressSendsIsntRead(t *testing.T) {
	p := Page{Controls: []Control{{Ref: "c1", Label: "Send", Submits: true, Sends: "d1"}}, Fields: []Field{{Ref: "f1", Label: "Name", Kind: "text", Sends: "d2", Name: "buyer"}}}
	if m := Mask(p, 0); m.Controls[0].Sends != "" || m.Fields[0].Sends != "" || m.Fields[0].Name != "" {
		t.Errorf("a read says what a press sends: %+v", m)
	}
	if p.Controls[0].Sends != "d1" || p.Fields[0].Sends != "d2" || p.Fields[0].Name != "buyer" {
		t.Errorf("the page itself lost it: %+v", p)
	}
}

// A control's own words make it submit, in each of the vector's languages:
// a refused word or one that sends or books. "Order by price" holds
// "order", a refused word, so it submits, as in the extension: no phrase
// is set apart from the refused words any more.
func TestControlsSubmitByTheirWords(t *testing.T) {
	for text, want := range map[string]bool{
		"Send": true, "Book now": true, "Delete account": true, "Réserver": true, "Absenden": true, "Guardar": true, "送信する": true,
		"Show more": false, "Sort by price": false, "Order by price": true, "Sender address": false, "Odeslat": false,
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

// Invariant: a GET mark that names its fields is the same mark only with the same enctype and the same names at the same counts, and a mark's fields are only urlencoded on a get, 1 to 64 names, each 1 to 64 times, each at most 128 bytes of UTF-8 with no control character, 2,048 bytes in all; anything else is no mark
// Category: authority
// Attack: a taf names a form by a mark with fewer names, a higher count, a value in a field's place, or a value riding in a name, so what goes out isn't what KIFF signed
// Refused: SameForm answers false (form_mismatch) and SaidForm and FormFields refuse it, so the worker holds nothing to it and the read drops the mark
func TestAFormMarkNamesItsFieldsExactly(t *testing.T) {
	mark := FormMark{Method: "get", Action: "https://shop.example/search", Enctype: FormURLEncoded, Fields: map[string]int{"q": 1, "colour": 3}}
	const head = `{"method":"get","action":"https://shop.example/search",`
	for said, want := range map[string]bool{
		head + `"enctype":"application/x-www-form-urlencoded","fields":{"q":1,"colour":3}}`:             true,
		head + `"fields":{"colour":3,"q":1},"enctype":"application/x-www-form-urlencoded"}`:             true,
		`{"method":"get","action":"https://shop.example/search"}`:                                       false,
		head + `"enctype":"application/x-www-form-urlencoded","fields":{"q":1}}`:                        false,
		head + `"enctype":"application/x-www-form-urlencoded","fields":{"q":1,"colour":4}}`:             false,
		head + `"enctype":"application/x-www-form-urlencoded","fields":{"q":1,"colour":3,"member":1}}`:  false,
		head + `"enctype":"application/x-www-form-urlencoded","fields":{"q":1,"colour":3.0}}`:           false,
		head + `"enctype":"application/x-www-form-urlencoded","fields":{"q":"blue tea","colour":3}}`:    false,
		head + `"enctype":"multipart/form-data","fields":{"q":1,"colour":3}}`:                           false,
		head + `"enctype":"application/x-www-form-urlencoded"}`:                                         false,
		head + `"enctype":"application/x-www-form-urlencoded","fields":{"q":1,"colour":3},"values":{}}`: false,
		head + `"enctype":"application/x-www-form-urlencoded","fields":[["q",1],["colour",3]]}`:         false,
		head + `"enctype":"application/x-www-form-urlencoded","fields":null}`:                           false,
	} {
		if got := SameForm(mark, json.RawMessage(said)); got != want {
			t.Errorf("%s: %v, want %v", said, got, want)
		}
	}
	// A two-key mark is still the same only as two keys.
	if SameForm(FormMark{Method: "get", Action: "https://shop.example/search"}, json.RawMessage(head+`"enctype":"application/x-www-form-urlencoded","fields":{"q":1}}`)) {
		t.Error("a four-key step matched a two-key mark")
	}
	long := strings.Repeat("n", 128)
	many := map[string]int{}
	for i := 0; i <= 64; i++ {
		many["f"+strconv.Itoa(i)] = 1
	}
	sixtyFour := map[string]int{}
	for i := 0; i < 64; i++ {
		sixtyFour["f"+strconv.Itoa(i)] = 1
	}
	// atTotal is names of n bytes in all: 100-byte names, and the rest in one
	// (for 2,048 and 2,049 the rest is 48 and 49 bytes).
	atTotal := func(n int) map[string]int {
		m := map[string]int{}
		for i := 0; n > 0; i++ {
			k := min(n, 100)
			name := fmt.Sprintf("%02d", i) + strings.Repeat("n", k-2)
			m[name] = 1
			n -= k
		}
		return m
	}
	total := map[string]int{}
	for i := 0; i < 17; i++ {
		total[string(rune('a'+i))+long[1:]] = 1
	}
	for name, f := range map[string]FormMark{
		"a get with numbers":    {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 1}, Counts: map[string]string{"q": "1"}},
		"no name's number":      {Method: "post", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 1}, Counts: map[string]string{"n": "1"}},
		"two numbers sent once": {Method: "post", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 1}, Counts: map[string]string{"q": "1, 3"}},
		"four digits":           {Method: "post", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 1}, Counts: map[string]string{"q": "1000"}},
		"a word for a number":   {Method: "post", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 1}, Counts: map[string]string{"q": "ten"}},
		"numbers, two keys":     {Method: "post", Action: "https://shop.example/s", Counts: map[string]string{"q": "1"}},
		"a get in parts":        {Method: "get", Action: "https://shop.example/s", Enctype: FormMultipart, Fields: map[string]int{"q": 1}},
		"a post, a search":      {Method: "post", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 1}, Search: true},
		"a post as plain text":  {Method: "post", Action: "https://shop.example/s", Enctype: "text/plain", Fields: map[string]int{"q": 1}},
		"fields, no enctype":    {Method: "get", Action: "https://shop.example/s", Fields: map[string]int{"q": 1}},
		"an enctype, no fields": {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded},
		"another enctype":       {Method: "get", Action: "https://shop.example/s", Enctype: "text/plain", Fields: map[string]int{"q": 1}},
		"a search of two keys":  {Method: "get", Action: "https://shop.example/s", Search: true},
		"no names":              {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{}},
		"an empty name":         {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"": 1}},
		"a zero count":          {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 0}},
		"a count over 64":       {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 65}},
		"65 names":              {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: many},
		"a name of 129 bytes":   {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{long + "n": 1}},
		"a name with a newline": {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q\nnote": 1}},
		"a name with U+0085":    {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q\u0085": 1}},
		"a name not UTF-8":      {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q\xff": 1}},
		"names over 2,048":      {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: total},
		"names at 2,049":        {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: atTotal(2049)},
		"a card number as name": {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"ref 4111 1111 1111 1111": 1}},
	} {
		if FormFields(f) {
			t.Errorf("%s: FormFields took it", name)
		}
		if maskForm(&f) != nil {
			t.Errorf("%s: the read kept the mark", name)
		}
	}
	for name, f := range map[string]FormMark{
		"two keys":               {Method: "get", Action: "https://shop.example/s"},
		"one name":               {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 1}},
		"a post naming fields":   {Method: "post", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 1}},
		"a post in parts":        {Method: "post", Action: "https://shop.example/s", Enctype: FormMultipart, Fields: map[string]int{"q": 1}},
		"a search":               {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"q": 1}, Search: true},
		"names at every bound":   {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{long: 64, "検索": 1}},
		"names in other scripts": {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"recherche[catégorie]": 2}},
		"64 names":               {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: sixtyFour},
		"names at 2,048":         {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: atTotal(2048)},
		"prototype names":        {Method: "get", Action: "https://shop.example/s", Enctype: FormURLEncoded, Fields: map[string]int{"constructor": 1, "toString": 1, "valueOf": 1, "__proto__": 1}},
	} {
		if !FormFields(f) {
			t.Errorf("%s: FormFields refused it", name)
		}
		if m := maskForm(&f); m == nil || !m.Same(f) {
			t.Errorf("%s: the read's mark is %+v", name, m)
		}
	}
}

// A step that names a form with fewer keys than the read's is told the read's form whole, every key it has: a refusal that showed
// its method and action alone read the same as the step's own form, and a taf sent it again unmended.
func TestAFormRefusedIsSaidWholeAsTheReadGivesIt(t *testing.T) {
	mark := FormMark{Method: "post", Action: "https://shop.example/cart", Enctype: FormURLEncoded, Fields: map[string]int{"item": 1, "quantity": 1}}
	page := Page{Controls: []Control{{Ref: "c1", Label: "Add to cart", Submits: true, Form: &mark}}}
	var st Step
	if err := json.Unmarshal([]byte(`{"click":"c1","label":"Add to cart","submits":true,"form":{"action":"https://shop.example/cart","method":"post"}}`), &st); err != nil {
		t.Fatal(err)
	}
	code, why := Matches(page, st)
	whole, _ := json.Marshal(mark)
	if code != CodeFormMismatch || !strings.Contains(why, "c1 sends "+string(whole)+", not ") {
		t.Fatalf("%s: %s", code, why)
	}
	// Said as the read gives it, the step matches.
	var again Step
	if err := json.Unmarshal([]byte(`{"click":"c1","label":"Add to cart","submits":true,"form":`+string(whole)+`}`), &again); err != nil {
		t.Fatal(err)
	}
	if code, why := Matches(page, again); code != "" {
		t.Fatalf("the read's own form: %s %s", code, why)
	}
}
