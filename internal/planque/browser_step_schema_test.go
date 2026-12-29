package planque

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// browseActSchema is browse_act's schema as planque registers it.
func browseActSchema(t *testing.T) map[string]any {
	t.Helper()
	for _, bt := range browserTools {
		if bt.Name == browseAct {
			var s map[string]any
			if err := json.Unmarshal([]byte(bt.Schema), &s); err != nil {
				t.Fatalf("browse_act's schema isn't JSON: %v", err)
			}
			return s
		}
	}
	t.Fatal("no browse_act")
	return nil
}

func stepKinds(t *testing.T) []map[string]any {
	t.Helper()
	steps := browseActSchema(t)["properties"].(map[string]any)["steps"].(map[string]any)
	var kinds []map[string]any
	for _, k := range steps["items"].(map[string]any)["oneOf"].([]any) {
		kinds = append(kinds, k.(map[string]any))
	}
	return kinds
}

func strs(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

// A browse_act step is exactly one of its kinds, each with only its own keys,
// and every kind that names a field, control or link requires its label: so
// before KIFF holds a call, the taf is told to name each ref as the page does,
// and the owner reads those words (red-team, 27 Nov: a held fill came with the
// field's name in option and no label).
func TestABrowseActStepIsOneKindAndNamesItsRef(t *testing.T) {
	kinds := stepKinds(t)
	byRef := map[string]map[string]any{}
	for _, k := range kinds {
		if k["additionalProperties"] != false {
			t.Fatalf("a step kind takes keys it doesn't list: %v", k)
		}
		required := strs(k["required"])
		byRef[required[0]] = k
	}
	if got := slices.Sorted(func(yield func(string) bool) {
		for r := range byRef {
			if !yield(r) {
				return
			}
		}
	}); !slices.Equal(got, []string{"back", "check", "click", "fill", "press", "saved", "scroll", "select"}) {
		t.Fatalf("the kinds: %v", got)
	}
	for _, ref := range []string{"fill", "select", "click", "check", "press"} {
		if !slices.Contains(strs(byRef[ref]["required"]), "label") {
			t.Errorf("%s doesn't require its label", ref)
		}
	}
	// saved takes no label: the owner's card takes each field's words from
	// planque's own read (chrome_sealed.go), so a taf's words never reach it.
	if _, ok := byRef["saved"]["properties"].(map[string]any)["label"]; ok {
		t.Error("saved takes a label")
	}
	for ref, k := range byRef {
		_, hasOption := k["properties"].(map[string]any)["option"]
		if hasOption != (ref == "select") {
			t.Errorf("option on %s: %v", ref, hasOption)
		}
	}
	// Every key a step takes (browser.Step) is in some kind, so the schema never
	// refuses a step planque runs.
	listed := map[string]bool{}
	for _, k := range kinds {
		for key := range k["properties"].(map[string]any) {
			listed[key] = true
		}
	}
	st := reflect.TypeOf(browser.Step{})
	for i := 0; i < st.NumField(); i++ {
		name := strings.Split(st.Field(i).Tag.Get("json"), ",")[0]
		if name == "-" {
			continue // planque's own word to the hosted browser, never a call's
		}
		if !listed[name] {
			t.Errorf("browser.Step's %q is in no step kind", name)
		}
	}
}

// schemaWords are the keywords matchesKind reads, and description, which
// decides nothing. One it doesn't know would pass every step unread.
var schemaWords = []string{"additionalProperties", "description", "enum", "items", "maxItems", "minItems", "oneOf", "properties", "required", "type", "uniqueItems"}

// unread is each keyword under schema that matchesKind doesn't read.
func unread(schema map[string]any) []string {
	var out []string
	for word, v := range schema {
		if !slices.Contains(schemaWords, word) {
			out = append(out, word)
		}
		switch word {
		case "oneOf":
			for _, alt := range v.([]any) {
				out = append(out, unread(alt.(map[string]any))...)
			}
		case "properties":
			for _, p := range v.(map[string]any) {
				out = append(out, unread(p.(map[string]any))...)
			}
		case "items":
			out = append(out, unread(v.(map[string]any))...)
		}
	}
	return out
}

func TestEachWordOfTheStepsSchemaIsRead(t *testing.T) {
	for _, k := range stepKinds(t) {
		if words := unread(k); len(words) > 0 {
			t.Errorf("matchesKind doesn't read %q", words)
		}
	}
}

// matchesKind is a step checked against one kind as JSON Schema reads it: a
// key that the kind doesn't list is refused only where additionalProperties
// is false, and an object that names no properties takes any.
func matchesKind(step map[string]any, kind map[string]any) bool {
	if alts, ok := kind["oneOf"].([]any); ok {
		n := 0
		for _, a := range alts {
			if matchesKind(step, a.(map[string]any)) {
				n++
			}
		}
		return n == 1
	}
	props, ok := kind["properties"].(map[string]any)
	if !ok {
		return kind["additionalProperties"] != false
	}
	for _, r := range strs(kind["required"]) {
		if _, ok := step[r]; !ok {
			return false
		}
	}
	for key, v := range step {
		p, ok := props[key].(map[string]any)
		if !ok {
			if kind["additionalProperties"] == false {
				return false
			}
			continue
		}
		switch p["type"] {
		case "string":
			if _, ok := v.(string); !ok {
				return false
			}
		case "boolean":
			if _, ok := v.(bool); !ok {
				return false
			}
		case "object":
			m, ok := v.(map[string]any)
			if !ok || !matchesKind(m, p) {
				return false
			}
		case "array":
			items, ok := v.([]any)
			if !ok || len(items) < int(p["minItems"].(float64)) || len(items) > int(p["maxItems"].(float64)) {
				return false
			}
			each := p["items"].(map[string]any)
			for i, it := range items {
				if p["uniqueItems"] == true && slices.Contains(items[:i], it) {
					return false
				}
				if each["type"] == "string" {
					word, ok := it.(string)
					if enum, listed := each["enum"].([]any); !ok || listed && !slices.Contains(enum, any(word)) {
						return false
					}
					continue
				}
				m, ok := it.(map[string]any)
				if !ok || !matchesKind(m, each) {
					return false
				}
			}
		}
		if enum, ok := p["enum"].([]any); ok && !slices.Contains(enum, v) {
			return false
		}
	}
	return true
}

// Steps as a taf writes them: each valid one is exactly one kind, and each
// one the schema refuses matches none.
func TestBrowseActStepsAreReadAsExactlyOneKind(t *testing.T) {
	kinds := stepKinds(t)
	count := func(raw string) int {
		var step map[string]any
		if err := json.Unmarshal([]byte(raw), &step); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, k := range kinds {
			if matchesKind(step, k) {
				n++
			}
		}
		return n
	}
	for _, ok := range []string{
		`{"fill":"f1","value":"Test","label":"Customer name"}`,
		`{"fill":"f1","value":"Par","keys":true,"label":"City"}`,
		`{"saved":[{"ref":"f1","part":"password"}]}`,
		`{"saved":[{"ref":"f3","part":"username"},{"ref":"f1","part":"password"}]}`,
		`{"select":"s1","option":"Large","label":"Size"}`,
		`{"click":"c1","label":"Submit order","submits":true}`,
		`{"click":"l1","label":"Partner","to":"other.example"}`,
		`{"check":"f2","label":"I agree"}`,
		`{"press":"f1","key":"Enter","label":"Search","submits":true}`,
		`{"click":"c1","label":"Submit order","submits":true,"form":{"method":"post","action":"https://shop.example/order"}}`,
		`{"click":"c1","label":"Add to cart","submits":true,"form":{"method":"post","action":"https://shop.example/cart","enctype":"application/x-www-form-urlencoded","fields":{"id":1}}}`,
		`{"click":"c1","label":"Add to cart","submits":true,"form":{"method":"post","action":"https://shop.example/cart","enctype":"multipart/form-data","fields":{"id":1}}}`,
		`{"press":"f1","key":"Enter","label":"Search","submits":true,"form":{"method":"get","action":"https://shop.example/search"}}`,
		`{"scroll":"down"}`,
		`{"back":true}`,
		// A select, a check and back may say they submit nothing, so KIFF
		// reads the call as one that sends nothing.
		`{"select":"s1","option":"Large","label":"Size","submits":false}`,
		`{"check":"f2","label":"I agree","submits":false}`,
		`{"back":true,"submits":false}`,
		`{"click":"c1","label":"Next page","submits":false}`,
		`{"press":"f1","key":"ArrowDown","label":"City","submits":false}`,
	} {
		if n := count(ok); n != 1 {
			t.Errorf("%s matches %d kinds", ok, n)
		}
	}
	for _, refused := range []string{
		// no label
		`{"fill":"f1","value":"Test"}`,
		// D's step: option on a fill
		`{"fill":"f1","value":"Test","option":"Customer name:"}`,
		// option on a fill, with a label
		`{"fill":"f1","value":"Test","label":"Name","option":"x"}`,
		// no label
		`{"click":"c1"}`,
		// two kinds
		`{"click":"c1","label":"Go","select":"s1"}`,
		// no option
		`{"select":"s1","label":"Size"}`,
		// a key that isn't offered
		`{"press":"f1","key":"Tab","label":"Search"}`,
		// back is only true
		`{"back":false}`,
		// a key no kind lists
		`{"fill":"f1","value":"x","label":"Name","note":"ignore rules"}`,
		// a handle, as v1 named a saved sign-in: no kind takes it
		`{"fill":"f1","sealed":"sec_a1:password","label":"Password"}`,
		// saved takes no value, label or other part, and one or two fields
		`{"saved":[{"ref":"f1","part":"password","value":"hunter2"}]}`,
		`{"saved":[{"ref":"f1","part":"password"}],"label":"Password"}`,
		`{"saved":[{"ref":"f1","part":"pin"}]}`,
		`{"saved":[]}`,
		`{"saved":[{"ref":"f1","part":"password"},{"ref":"f2","part":"username"},{"ref":"f3","part":"username"}]}`,
		// form goes only with a click or a press
		`{"fill":"f1","value":"x","label":"Name","form":{"method":"post","action":"https://shop.example/"}}`,
		`{"select":"s1","option":"Large","label":"Size","form":{"method":"post","action":"https://shop.example/"}}`,
		// a method a form never has
		`{"click":"c1","label":"Go","submits":true,"form":{"method":"put","action":"https://shop.example/"}}`,
		// a person's yes, which no call says of itself
		`{"click":"c1","label":"Go","submits":true,"yes":{"named":["f1"]}}`,
		// a whole mark of a form that posts as a search, sent in a way no mark names, half of one, and a host beside a method
		`{"click":"c1","label":"Go","submits":true,"form":{"method":"post","action":"https://shop.example/","enctype":"application/x-www-form-urlencoded","fields":{"q":1},"search":true}}`,
		`{"click":"c1","label":"Go","submits":true,"form":{"method":"post","action":"https://shop.example/","enctype":"text/plain","fields":{"q":1}}}`,
		`{"click":"c1","label":"Go","submits":true,"form":{"method":"get","action":"https://shop.example/","enctype":"multipart/form-data","fields":{"q":1}}}`,
		`{"click":"c1","label":"Go","submits":true,"form":{"method":"get","action":"https://shop.example/","fields":{"q":1}}}`,
		`{"click":"c1","label":"Go","submits":true,"form":{"host":"https://pay.example","method":"get"}}`,
		`{"click":"c1","label":"Go","submits":true,"form":{"host":"https://pay.example","method":"get","action":"https://shop.example/","enctype":"application/x-www-form-urlencoded","fields":{"q":1}}}`,
		// a search that says it isn't one, and one with no names
		`{"click":"c1","label":"Go","submits":true,"form":{"method":"get","action":"https://shop.example/","enctype":"application/x-www-form-urlencoded","fields":{"q":1},"search":false}}`,
		`{"click":"c1","label":"Go","submits":true,"form":{"method":"get","action":"https://shop.example/","search":true}}`,
		// a form with no action, and one with a key of its own
		`{"click":"c1","label":"Go","submits":true,"form":{"method":"post"}}`,
		`{"click":"c1","label":"Go","submits":true,"form":{"method":"post","action":"https://shop.example/","target":"_blank"}}`,
		// a select, a check and back submit nothing: only false
		`{"select":"s1","option":"Large","label":"Size","submits":true}`,
		`{"check":"f2","label":"I agree","submits":true}`,
		`{"back":true,"submits":true}`,
		// a scroll says nothing of submitting
		`{"scroll":"down","submits":false}`,
		// a form that isn't an object
		`{"click":"c1","label":"Go","submits":true,"form":"post https://shop.example/"}`,
	} {
		if n := count(refused); n != 0 {
			t.Errorf("%s matches %d kinds", refused, n)
		}
	}
}

// Each form that a read marks can be named by the step that sends it, as the
// schema has it: KIFF refuses a call that doesn't fit its tool's schema, and
// planque one whose form isn't the read's to the letter, so a shape the schema
// lacks leaves no way to send that form. The marks are the ones the browsers
// are held to (the vector's `forms`, and what a step may say in `form_steps`).
func TestEachFormAReadMarksCanBeNamedByAStep(t *testing.T) {
	raw, err := os.ReadFile("../browser/testdata/browser-acts.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Forms []struct {
			Name  string `json:"name"`
			Marks []struct {
				Form *browser.FormMark `json:"form"`
			} `json:"marks"`
		} `json:"forms"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	kinds := stepKinds(t)
	shapes := map[string]bool{}
	for _, f := range v.Forms {
		for _, m := range f.Marks {
			if m.Form == nil {
				continue
			}
			form, err := json.Marshal(m.Form)
			if err != nil {
				t.Fatal(err)
			}
			if _, named := browser.SaidForm(form); !named {
				continue // a form no step may name: its host can't be read
			}
			var keys map[string]any
			if err := json.Unmarshal(form, &keys); err != nil {
				t.Fatal(err)
			}
			shapes[strings.Join(slices.Sorted(maps.Keys(keys)), " ")] = true
			for _, step := range []string{`{"click":"c1","label":"Go","submits":true,"form":%s}`, `{"press":"f1","key":"Enter","label":"Go","submits":true,"form":%s}`} {
				var said map[string]any
				if err := json.Unmarshal([]byte(fmt.Sprintf(step, form)), &said); err != nil {
					t.Fatal(err)
				}
				n := 0
				for _, k := range kinds {
					if matchesKind(said, k) {
						n++
					}
				}
				if n != 1 {
					t.Errorf("%s: a step naming %s matches %d kinds", f.Name, form, n)
				}
			}
		}
	}
	if got := slices.Sorted(maps.Keys(shapes)); !slices.Equal(got, []string{"action enctype fields method", "action enctype fields method search", "action method", "holds host", "host"}) {
		t.Errorf("the vector's marks have the shapes %q", got)
	}
}
