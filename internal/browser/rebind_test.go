package browser

import "testing"

func rebindPage(fields []Field, controls []Control) Page {
	return Page{URL: "https://shop.example/s", Fields: fields, Controls: controls}
}

func kinds(m map[string]string) func(string) string { return func(r string) string { return m[r] } }

// An approved step moves to the one part of the page its words and kind fit now.
func TestRebindMovesAStepToTheOnePartItFits(t *testing.T) {
	p := rebindPage([]Field{{Ref: "f7", Label: "Search", Kind: "search"}}, []Control{{Ref: "c4", Label: "Go", Submits: true}})
	steps := []Step{{Fill: "f1", Value: "lamp", Label: "Search"}, {Click: "c1", Label: "Go", Submits: true}, {Scroll: "down"}}
	out, code, why := Rebind(p, steps, kinds(map[string]string{"f1": "search", "c1": "control"}))
	if code != "" {
		t.Fatalf("refused: %s %s", code, why)
	}
	if out[0].Fill != "f7" || out[0].Value != "lamp" || out[1].Click != "c4" || out[2].Scroll != "down" {
		t.Fatalf("moved to %+v", out)
	}
}

// Invariant: an approved fill is never put on a field of another kind, so a search the owner approved never types into a password field that now has its words
func TestRebindNeverMovesAFillToAPasswordField(t *testing.T) {
	p := rebindPage([]Field{{Ref: "f2", Label: "Search", Kind: "password"}}, nil)
	_, code, _ := Rebind(p, []Step{{Fill: "f1", Value: "lamp", Label: "Search"}}, kinds(map[string]string{"f1": "search"}))
	if code != CodeApprovedStepGone {
		t.Fatalf("a search fill on a password field: %q", code)
	}
}

// Two parts that fit, none, a step without words, or a ref the approved read didn't have: nothing moves.
func TestRebindRefusesAnythingButOneFit(t *testing.T) {
	two := rebindPage([]Field{{Ref: "f2", Label: "Search", Kind: "search"}, {Ref: "f3", Label: "Search", Kind: "search"}}, nil)
	none := rebindPage([]Field{{Ref: "f2", Label: "Email", Kind: "email"}}, nil)
	was := kinds(map[string]string{"f1": "search"})
	fill := Step{Fill: "f1", Value: "lamp", Label: "Search"}
	for name, c := range map[string]struct {
		p  Page
		st Step
		w  func(string) string
	}{
		"two":      {two, fill, was},
		"none":     {none, fill, was},
		"no words": {two, Step{Fill: "f1", Value: "lamp"}, was},
		"not kept": {two, fill, kinds(nil)},
		"submits":  {rebindPage(nil, []Control{{Ref: "c2", Label: "Go"}}), Step{Click: "c1", Label: "Go", Submits: true}, kinds(map[string]string{"c1": "control"})},
	} {
		if out, code, _ := Rebind(c.p, []Step{c.st}, c.w); code != CodeApprovedStepGone || out != nil {
			t.Fatalf("%s: %q %+v", name, code, out)
		}
	}
}
