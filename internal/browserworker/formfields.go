package browserworker

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
)

// A held form's fields. A click that says what its form sends (formhold.go)
// is held, beyond the mark's method and address, to the exact request the
// form the read found would send, with only the act's own typed words and
// choices in it: the page's script can't add, drop, rename or rewrite a field
// between the read and the request, nor append one as the form is sent (a
// formdata listener). The read's fields stay in the worker's own memory, never
// in an answer: only names and counts would ever travel.
//
//   - At the act's read (Open, Look): formread.js "snap", in an isolated world,
//     keeps every form's fields as the read found them.
//   - Each step that types into a field pins that field to the typed words;
//     one that chooses or ticks frees it.
//   - At the marked click: formread.js "arm" reads the form again and builds,
//     by hand, the urlencoded request it would send. Any field other than the
//     read's or the step's refuses the click before anything goes.
//   - At the request: a GET's query, or a POST's body, must be those bytes
//     exactly (formhold.go blocks), or it's failed before it leaves.

//go:embed formread.js
var formReadJS string

// formSnap is one form's fields at the act's read, by its submit controls'
// refs.
type formSnap struct {
	Controls []string        `json:"controls"`
	Fields   json.RawMessage `json:"fields"`
}

// formFields is a session's read forms and what the act's steps did to them.
type formFields struct {
	byControl map[string]json.RawMessage
	pinned    map[string]string
	free      map[string]bool
}

// snapForms keeps the read's forms; a read the isolated world can't do keeps
// none, and every marked click is then refused (armForm).
func (s *session) snapForms(ctx context.Context) {
	s.fields = formFields{byControl: map[string]json.RawMessage{}, pinned: map[string]string{}, free: map[string]bool{}}
	id, err := s.treeContext(ctx)
	if err != nil {
		return
	}
	raw, err := s.treeEval(ctx, id, "("+formReadJS+")('snap', null)")
	if err != nil {
		return
	}
	var text string
	var forms []formSnap
	if json.Unmarshal(raw, &text) != nil || json.Unmarshal([]byte(text), &forms) != nil {
		return
	}
	for _, f := range forms {
		for _, c := range f.Controls {
			s.fields.byControl[c] = f.Fields
		}
	}
}

// stepTouches records what a step does to a field before it runs: typed
// words pin it, a choice or a tick frees it.
func (s *session) stepTouches(fill, value, selected, ticked string) {
	if s.fields.pinned == nil {
		return
	}
	if fill != "" {
		s.fields.pinned[fill] = value
	}
	for _, r := range []string{selected, ticked} {
		if r != "" {
			s.fields.free[r] = true
		}
	}
}

// armForm is the request control's form would send now, or why the hold
// can't hold it.
func (s *session) armForm(ctx context.Context, control string) (string, error) {
	snap, ok := s.fields.byControl[control]
	if !ok {
		return "", errors.New("the read found no form for this control")
	}
	free := []string{}
	for r := range s.fields.free {
		free = append(free, r)
	}
	arg, _ := json.Marshal(map[string]any{"control": control, "snap": snap, "pinned": s.fields.pinned, "free": free})
	id, err := s.treeContext(ctx)
	if err != nil {
		return "", err
	}
	raw, err := s.treeEval(ctx, id, "("+formReadJS+")('arm', "+string(arg)+")")
	if err != nil {
		return "", err
	}
	var text string
	var out struct {
		Body *string `json:"body"`
		Why  string  `json:"why"`
	}
	if json.Unmarshal(raw, &text) != nil || json.Unmarshal([]byte(text), &out) != nil {
		return "", errors.New("the form couldn't be read")
	}
	if out.Body == nil {
		return "", errors.New(out.Why)
	}
	return *out.Body, nil
}
