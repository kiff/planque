package browserworker

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	"github.com/kiff/planque/internal/browser"
)

// A held form's fields. A click that says what its form sends (formhold.go)
// is held, beyond the mark's method and address, to the exact request the
// form the read found would send, with exactly what the act's own steps did
// to it: the page's script can't add, drop, rename or rewrite a field, or
// undo or change a choice, between the read and the request, nor append one
// as the form is sent (a formdata listener). The read's fields stay in the
// worker's own memory, never in an answer.
//
//   - At a read of a new document: formread.js "snap", in an isolated world,
//     before and after the read. The two must be the same, or the document
//     keeps no forms and every marked click on it is refused: a page that
//     changed a form while it was read is never vouched for.
//   - Each step that typed, ticked, picked or chose: formread.js "touch"
//     writes exactly what the step did into the kept forms (a radio's whole
//     group with it). A step that failed changes nothing.
//   - At the marked click: formread.js "arm" reads the form again. Every
//     field must be the kept one, and the request it would send is built by
//     hand, urlencoded or in parts (multipart). Anything else refuses the click before anything goes.
//   - At the request: a GET's query, or a POST's body, must be those bytes
//     exactly (formhold.go blocks), or it's failed before it leaves.

//go:embed formread.js
var formReadSrc string

// formReadJS is formread.js with page.js's own rule on a field's kind in it.
var formReadJS = withKinds(formReadSrc, pageJS)

// withKinds is src with page's rule on what a field is (a password, a card, a
// code, somebody's own detail) in place of its line for it, so a read and a
// held form never go by two. A script without its mark is a build mistake: it
// panics at start.
func withKinds(src, page string) string {
	const at = "  /* page.js: a field's kind */\n"
	_, kinds, begins := strings.Cut(page, "  // A field's kind by its names and words")
	kinds, _, ends := strings.Cut(kinds, "  // What a submit sends (row 5")
	if strings.Count(src, at) != 1 || !begins || !ends {
		panic("browserworker: a field's kind isn't where formread.js takes it from")
	}
	return strings.Replace(src, at, "  // A field's kind by its names and words"+kinds, 1)
}

// formFields is the current document's read forms, as the act's steps left
// them.
type formFields struct {
	loader string
	forms  json.RawMessage
	// touched are the refs that steps filled or chose in since the read.
	touched map[string]bool
}

// armedForm is what a control's form would send, read by the worker: its
// query (get) or body (post), or a multipart body's names and values in their
// order (multipart.go), the whole address a post goes to, the refs of
// the form's fields, and the address its page is on.
type armedForm struct {
	Body  string      `json:"body"`
	Parts [][2]string `json:"parts"`
	To    string      `json:"to"`
	Refs  []string    `json:"refs"`
	From  string      `json:"from"`
	Posts bool        `json:"posts"` // the form's own method, read in the page
	// What its person wasn't shown of it (formread.js): Secret, the form has a
	// password, a card, a code or a file in it; Unsaid, the refs of what the
	// page shows filled in and the call wrote in no step; Unshown, something of
	// theirs that the page doesn't show.
	Secret  bool     `json:"secret"`
	Unsaid  []string `json:"unsaid"`
	Unshown bool     `json:"unshown"`
}

// readForms is formread.js "snap" on the current document.
func (s *session) readForms(ctx context.Context) (json.RawMessage, error) {
	id, err := s.treeContext(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := s.treeEval(ctx, id, "("+formReadJS+")('snap', null)")
	if err != nil {
		return nil, err
	}
	var text string
	if json.Unmarshal(raw, &text) != nil || !json.Valid([]byte(text)) {
		return nil, errors.New("the forms couldn't be read")
	}
	return json.RawMessage(text), nil
}

// readPage is a read of the page that keeps its forms when its document is
// new: read before and after the page's read, and kept only when both are the
// same, ignoring the refs the read gives. The same document keeps what its
// steps did.
func (s *session) readPage(ctx context.Context) (browser.Page, error) {
	if _, err := s.treeContext(ctx); err != nil || s.tree.loader == s.fields.loader {
		return s.page(ctx)
	}
	before, errBefore := s.readForms(ctx)
	p, err := s.page(ctx)
	if err != nil {
		return p, err
	}
	s.fields = formFields{}
	after, errAfter := s.readForms(ctx)
	if errBefore == nil && errAfter == nil && sameForms(before, after) {
		s.fields = formFields{loader: s.tree.loader, forms: after}
	}
	return p, nil
}

// sameForms says two reads of the forms found the same fields, values and
// choices, whatever refs the page's read gave between them.
func sameForms(a, b json.RawMessage) bool {
	strip := func(raw json.RawMessage) any {
		var forms []map[string]any
		if json.Unmarshal(raw, &forms) != nil {
			return nil
		}
		for _, f := range forms {
			delete(f, "controls")
			fields, _ := f["fields"].([]any)
			for _, x := range fields {
				if m, ok := x.(map[string]any); ok {
					delete(m, "ref")
				}
			}
		}
		return forms
	}
	x, y := strip(a), strip(b)
	return x != nil && reflect.DeepEqual(x, y)
}

// stepTouched writes what a step that ran did to the kept forms.
func (s *session) stepTouched(ctx context.Context, step browser.Step) {
	if s.fields.forms == nil || step.Fill == "" && step.Select == "" {
		return
	}
	arg, _ := json.Marshal(map[string]any{"forms": s.fields.forms, "step": step})
	id, err := s.treeContext(ctx)
	if err != nil {
		s.fields = formFields{}
		return
	}
	raw, err := s.treeEval(ctx, id, "("+formReadJS+")('touch', "+string(arg)+")")
	var text string
	if err != nil || json.Unmarshal(raw, &text) != nil || !json.Valid([]byte(text)) {
		s.fields = formFields{}
		return
	}
	s.fields.forms = json.RawMessage(text)
	if s.fields.touched == nil {
		s.fields.touched = map[string]bool{}
	}
	s.fields.touched[step.Ref()] = true
}

// armForm is what control's form would send now by method, or why the hold
// can't hold it. wrote are the fields that this call's own steps filled.
func (s *session) armForm(ctx context.Context, control, method string, wrote []string) (armedForm, error) {
	id, err := s.treeContext(ctx)
	if err != nil {
		return armedForm{}, err
	}
	if s.fields.forms == nil || s.tree.loader != s.fields.loader {
		return armedForm{}, errors.New("the read kept no forms on this page")
	}
	arg, _ := json.Marshal(map[string]any{"control": control, "method": method, "forms": s.fields.forms, "wrote": wrote})
	raw, err := s.treeEval(ctx, id, "("+formReadJS+")('arm', "+string(arg)+")")
	if err != nil {
		return armedForm{}, err
	}
	var text string
	var out struct {
		armedForm
		Why string `json:"why"`
	}
	if json.Unmarshal(raw, &text) != nil || json.Unmarshal([]byte(text), &out) != nil {
		return armedForm{}, errors.New("the form couldn't be read")
	}
	if out.Why != "" || out.To == "" {
		return armedForm{}, errors.New("the form can't be held: " + out.Why)
	}
	return out.armedForm, nil
}
