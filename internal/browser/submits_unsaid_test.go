package browser

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Invariant: a fill step that leaves submits out runs as submits: false, so a
// reader of the call may read it that way: one that sends what's typed is
// refused at the page unless it says submits: true, on any page.
func TestAFillThatLeavesSubmitsOutRunsAsFalseAndIsRefusedWhereItSends(t *testing.T) {
	pages := map[string]Page{
		"a shop's cart": {
			URL:      "https://pens.example/cart",
			Fields:   []Field{{Ref: "f1", Label: "Quantity", Kind: "number"}, {Ref: "f2", Label: "Email for the receipt", Kind: "email", Personal: true}},
			Controls: []Control{{Ref: "c1", Label: "Add to cart", Submits: true}},
		},
		"a restaurant's booking, in French": {
			URL:      "https://bistrot.example/reserver",
			Fields:   []Field{{Ref: "f1", Label: "Nombre de personnes", Kind: "number"}, {Ref: "f2", Label: "Votre nom", Kind: "text", Personal: true}},
			Controls: []Control{{Ref: "c1", Label: "Réserver", Submits: true}},
		},
	}
	for name, p := range pages {
		t.Run(name, func(t *testing.T) {
			step := func(raw string) Step {
				var s Step
				if err := json.Unmarshal([]byte(raw), &s); err != nil {
					t.Fatal(err)
				}
				return s
			}
			plain, personal := p.Fields[0], p.Fields[1]
			// A plain field's fill with submits left out is the same step as
			// one that says false.
			unsaid := step(`{"fill":"f1","value":"5","label":"` + plain.Label + `"}`)
			said := step(`{"fill":"f1","value":"5","label":"` + plain.Label + `","submits":false}`)
			if !reflect.DeepEqual(unsaid, said) {
				t.Fatalf("left out and false aren't the same step: %+v, %+v", unsaid, said)
			}
			if code, why := Matches(p, unsaid); code != "" {
				t.Errorf("a plain fill with submits left out: %s %s", code, why)
			}
			// A personal field's fill sends what's typed: left out, it's refused.
			sends := step(`{"fill":"f2","value":"Ana","label":"` + personal.Label + `"}`)
			if code, _ := Matches(p, sends); code != CodeLabelMismatch {
				t.Errorf("a personal field's fill with submits left out: %q, want %q", code, CodeLabelMismatch)
			}
			sends.Submits = true
			if code, why := Matches(p, sends); code != "" {
				t.Errorf("a personal field's fill that says submits: true: %s %s", code, why)
			}
		})
	}
}
